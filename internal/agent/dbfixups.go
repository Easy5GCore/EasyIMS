package agent

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// dbFixup repairs a database the stock Kamailio schemas leave unusable.
// The SQL is fixed here; a request only names the fixups to run, so the API
// can never send the agent SQL of its own.
type dbFixup func(ctx context.Context, db string) (string, error)

var dbFixups = map[string]dbFixup{
	"scscf_subscriber_view": fixScscfSubscriberView,
	"scscf_acc_extra":       fixScscfAccExtra,
	"pcscf_n5_reg_table":    fixPcscfN5RegTable,
	"pcscf_ue_acc_table":    fixPcscfUeAccTable,
}

// fixScscfSubscriberView: ims_usrloc_scscf keeps reginfo subscriptions in
// subscriber_scscf, but its hand-written SQL (usrloc_db.c, the impu_subscriber
// joins) names the table "subscriber". At start-up with stored registrations
// that query failed against auth_db's subscriber table (no presentity_uri)
// and Kamailio 6.0.5 crashed in a restart loop. A view gives those queries the
// right table. auth_db's table is dropped only if it is empty; the S-CSCF does
// not use auth_db.
func fixScscfSubscriberView(ctx context.Context, db string) (string, error) {
	out, err := mariadb(ctx, "", fmt.Sprintf(
		"SELECT table_type FROM information_schema.tables WHERE table_schema=%s AND table_name='subscriber';", sqlString(db)))
	if err != nil {
		return "", err
	}
	note := "view created"
	if strings.TrimSpace(out) == "BASE TABLE" {
		n, err := mariadb(ctx, db, "SELECT COUNT(*) FROM `subscriber`;")
		if err != nil {
			return "", err
		}
		if rows, _ := strconv.Atoi(strings.TrimSpace(n)); rows > 0 {
			return "", fmt.Errorf("%s.subscriber is a table with %d rows; not replacing it with the usrloc view", db, rows)
		}
		if _, err := mariadb(ctx, db, "DROP TABLE `subscriber`;"); err != nil {
			return "", err
		}
		note = "empty auth table replaced by the view"
	}
	if _, err := mariadb(ctx, db, "CREATE OR REPLACE VIEW `subscriber` AS SELECT * FROM `subscriber_scscf`;"); err != nil {
		return "", err
	}
	return note, nil
}

// accExtraColumns are the columns the S-CSCF's acc db_extra writes beyond
// the stock schema: the user parts, and the facts call records (ADR-0036)
// are built from. All are strings (acc sends an unset value as "").
var accExtraColumns = []struct {
	name string
	size int
}{
	{"src_user", 128}, {"dst_user", 128}, {"start_ts", 16},
	{"pani_a", 200}, {"pani_b", 200}, {"video_o", 1}, {"video_a", 1},
	{"hist", 500}, {"dir", 8},
}

// fixScscfAccExtra adds the columns the S-CSCF's acc db_extra writes
// (accExtraColumns). Without them every CDR insert failed (MySQL 1054).
func fixScscfAccExtra(ctx context.Context, db string) (string, error) {
	var sql strings.Builder
	for _, t := range []string{"acc", "missed_calls"} {
		var cols []string
		for _, c := range accExtraColumns {
			cols = append(cols, fmt.Sprintf("ADD COLUMN IF NOT EXISTS `%s` VARCHAR(%d) NOT NULL DEFAULT ''", c.name, c.size))
		}
		fmt.Fprintf(&sql, "ALTER TABLE `%s` %s;\n", t, strings.Join(cols, ", "))
	}
	if _, err := mariadb(ctx, db, sql.String()); err != nil {
		return "", err
	}
	return "acc and missed_calls have the call-record columns", nil
}

// fixPcscfN5RegTable creates the table the P-CSCF's n5_reg htable (its N5
// application sessions of registered UEs) is saved to at shutdown and loaded
// from at start. It has the htable schema; a table of its own because
// htable's dbmode=1 empties its table before saving, which would wipe the
// ue_access entries kept in the shared "htable" table.
func fixPcscfN5RegTable(ctx context.Context, db string) (string, error) {
	if _, err := mariadb(ctx, db, "CREATE TABLE IF NOT EXISTS `n5_reg` LIKE `htable`;"); err != nil {
		return "", err
	}
	return "n5_reg exists", nil
}

// fixPcscfUeAccTable creates the table the P-CSCF's ue_acc htable (each
// registered UE's access record: access, its source and times, the packet
// core's last report) is saved to and loaded from at start. The htable
// schema, in a table of its own for the same reason as n5_reg.
func fixPcscfUeAccTable(ctx context.Context, db string) (string, error) {
	if _, err := mariadb(ctx, db, "CREATE TABLE IF NOT EXISTS `ue_acc` LIKE `htable`;"); err != nil {
		return "", err
	}
	return "ue_acc exists", nil
}
