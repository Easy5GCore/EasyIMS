package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

var (
	dbIdentRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	// Databases the agent may create, and the schemas it may load.
	allowedDatabases = []string{"pcscf", "icscf", "scscf", "ims_hss_db", "easyims", "mmtel", "mms"}
	allowedSchemas   = []string{"standard", "presence", "usrloc", "ims_usrloc_pcscf", "ims_usrloc_scscf", "ims_dialog",
		"ims_charging", "ims_icscf", "acc", "auth_db", "dialog", "dispatcher", "htable", "siptrace", "permissions", "sca"}
	// Tables seed rows may go into.
	allowedSeedTables = []string{"nds_trusted_domains", "s_cscf", "s_cscf_capabilities"}
	createTableRe     = regexp.MustCompile("(?i)CREATE TABLE\\s+`?([A-Za-z0-9_]+)`?")
)

const kamailioSchemaDir = "/usr/share/kamailio/mysql"

func sqlString(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\x00", `\0`, "\n", `\n`, "\r", `\r`, "\x1a", `\Z`)
	return "'" + r.Replace(s) + "'"
}

// mariadb runs SQL as root over the local socket. SQL is passed on stdin
// so values never appear in the process list.
func mariadb(ctx context.Context, db, sql string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	args := []string{"--batch", "--skip-column-names"}
	if db != "" {
		args = append(args, db)
	}
	cmd := exec.CommandContext(ctx, "mariadb", args...)
	cmd.Stdin = strings.NewReader(sql)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		return "", fmt.Errorf("mariadb: %v: %s", err, msg)
	}
	return out.String(), nil
}

func tableExists(ctx context.Context, db, table string) (bool, error) {
	out, err := mariadb(ctx, "", fmt.Sprintf("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=%s AND table_name=%s;", sqlString(db), sqlString(table)))
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) != "0", nil
}

func (s *Server) handleDBProvision(w http.ResponseWriter, r *http.Request) {
	var req agentapi.DBProvisionRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	if !dbIdentRe.MatchString(req.Database) || !slices.Contains(allowedDatabases, req.Database) {
		writeErr(w, http.StatusForbidden, "forbidden", fmt.Errorf("database %q is not allowed", req.Database))
		return
	}
	if !dbIdentRe.MatchString(req.User) || req.User == "root" {
		writeErr(w, http.StatusBadRequest, "invalid", fmt.Errorf("invalid user name %q", req.User))
		return
	}
	if len(req.Password) < 16 {
		writeErr(w, http.StatusBadRequest, "invalid", fmt.Errorf("password too short"))
		return
	}
	for _, sc := range req.Schemas {
		if !slices.Contains(allowedSchemas, sc) {
			writeErr(w, http.StatusForbidden, "forbidden", fmt.Errorf("schema %q is not allowed", sc))
			return
		}
	}
	ctx := r.Context()
	resp := agentapi.DBProvisionResponse{LoadedSchemas: []string{}, SeededTables: []string{}}

	exists, err := mariadb(ctx, "", fmt.Sprintf("SELECT COUNT(*) FROM information_schema.schemata WHERE schema_name=%s;", sqlString(req.Database)))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	resp.Created = strings.TrimSpace(exists) == "0"
	if req.MaxConnections > 0 {
		if req.MaxConnections > 100000 {
			writeErr(w, http.StatusBadRequest, "invalid", fmt.Errorf("max_connections %d is too high", req.MaxConnections))
			return
		}
		// Raise only: lowering under load would refuse running services.
		if _, err := mariadb(ctx, "", fmt.Sprintf("SET GLOBAL max_connections = GREATEST(@@GLOBAL.max_connections, %d);", req.MaxConnections)); err != nil {
			writeErr(w, http.StatusInternalServerError, "failed", fmt.Errorf("raising max_connections: %w", err))
			return
		}
	}
	pw := sqlString(req.Password)
	stmt := fmt.Sprintf("CREATE DATABASE IF NOT EXISTS `%s` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;\n", req.Database)
	for _, host := range []string{"localhost", "127.0.0.1"} {
		stmt += fmt.Sprintf("CREATE USER IF NOT EXISTS '%s'@'%s' IDENTIFIED BY %s;\n", req.User, host, pw)
		stmt += fmt.Sprintf("ALTER USER '%s'@'%s' IDENTIFIED BY %s;\n", req.User, host, pw)
		stmt += fmt.Sprintf("GRANT ALL PRIVILEGES ON `%s`.* TO '%s'@'%s';\n", req.Database, req.User, host)
	}
	stmt += "FLUSH PRIVILEGES;\n"
	if _, err := mariadb(ctx, "", stmt); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}

	for _, sc := range req.Schemas {
		file := kamailioSchemaDir + "/" + sc + "-create.sql"
		b, err := os.ReadFile(file)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "failed", fmt.Errorf("schema %s: %w", sc, err))
			return
		}
		m := createTableRe.FindStringSubmatch(string(b))
		if m != nil {
			ok, err := tableExists(ctx, req.Database, m[1])
			if err != nil {
				writeErr(w, http.StatusInternalServerError, "failed", err)
				return
			}
			if ok {
				continue
			}
		}
		// "standard" creates the version table that other schemas insert into.
		if _, err := mariadb(ctx, req.Database, string(b)); err != nil {
			writeErr(w, http.StatusInternalServerError, "failed", fmt.Errorf("schema %s: %w", sc, err))
			return
		}
		resp.LoadedSchemas = append(resp.LoadedSchemas, sc)
	}

	for _, name := range req.Fixups {
		fix, ok := dbFixups[name]
		if !ok {
			writeErr(w, http.StatusForbidden, "forbidden", fmt.Errorf("unknown database fixup %q", name))
			return
		}
		note, err := fix(ctx, req.Database)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "failed", fmt.Errorf("fixup %s: %w", name, err))
			return
		}
		s.log.Info("database fixup applied", "database", req.Database, "fixup", name, "result", note)
	}
	for _, sd := range req.Seed {
		if !slices.Contains(allowedSeedTables, sd.Table) {
			writeErr(w, http.StatusForbidden, "forbidden", fmt.Errorf("seeding %q is not allowed", sd.Table))
			return
		}
		cnt, err := mariadb(ctx, req.Database, fmt.Sprintf("SELECT COUNT(*) FROM `%s`;", sd.Table))
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "failed", err)
			return
		}
		if strings.TrimSpace(firstLine(cnt)) != "0" {
			continue
		}
		var cols []string
		for _, c := range sd.Columns {
			if !dbIdentRe.MatchString(c) {
				writeErr(w, http.StatusBadRequest, "invalid", fmt.Errorf("invalid column %q", c))
				return
			}
			cols = append(cols, "`"+c+"`")
		}
		var sql strings.Builder
		for _, row := range sd.Rows {
			if len(row) != len(cols) {
				writeErr(w, http.StatusBadRequest, "invalid", fmt.Errorf("row has %d values for %d columns", len(row), len(cols)))
				return
			}
			vals := make([]string, len(row))
			for i, v := range row {
				vals[i] = sqlString(v)
			}
			fmt.Fprintf(&sql, "INSERT INTO `%s` (%s) VALUES (%s);\n", sd.Table, strings.Join(cols, ","), strings.Join(vals, ","))
		}
		if _, err := mariadb(ctx, req.Database, sql.String()); err != nil {
			writeErr(w, http.StatusInternalServerError, "failed", err)
			return
		}
		resp.SeededTables = append(resp.SeededTables, sd.Table)
	}
	s.log.Info("database provisioned", "database", req.Database, "user", req.User, "created", resp.Created, "schemas", resp.LoadedSchemas)
	writeJSON(w, resp)
}

func firstLine(s string) string {
	sc := bufio.NewScanner(strings.NewReader(s))
	if sc.Scan() {
		return sc.Text()
	}
	return ""
}

// handleDBMaxConnections raises max_connections to at least the asked value
// (SET GLOBAL: not written to the binary log, so a standby node of a pair,
// whose database is a replica, can run it).
func (s *Server) handleDBMaxConnections(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MaxConnections int `json:"max_connections"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	if req.MaxConnections <= 0 || req.MaxConnections > 100000 {
		writeErr(w, http.StatusBadRequest, "invalid", fmt.Errorf("max_connections %d is out of range", req.MaxConnections))
		return
	}
	if _, err := mariadb(r.Context(), "", fmt.Sprintf("SET GLOBAL max_connections = GREATEST(@@GLOBAL.max_connections, %d);", req.MaxConnections)); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}
