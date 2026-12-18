package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// Read-only status queries to the IMS daemons. Only the methods listed here
// can be called: nothing that changes state goes through this path.

var kamRoles = map[string]bool{"pcscf": true, "icscf": true, "scscf": true, "tas": true}

var kamMethods = map[string]bool{
	"core.uptime": true, "core.version": true, "core.info": true, "core.shmmem": true,
	"core.tcp_info": true, "core.sockets_list": true, "core.psx": true,
	"stats.fetch": true, "stats.get_statistics": true,
	"tm.stats": true, "sl.stats": true,
	"cdp.list_peers": true,
	"ulpcscf.status": true, "ulscscf.status": true, "ulscscf.showimpu": true,
	"dispatcher.list": true, "rtpengine.show": true,
	"dlg2.list": true, "dlg.list": true,
	"htable.dump": true,
}

// kamTables are the htables htable.dump may read, by role: the P-CSCF's
// record of each UE's access and of refused Wi-Fi registrations (ADR-0028).
// Nothing secret is in them; other tables (IPsec clients, N5 sessions)
// stay closed.
var kamTables = map[string]map[string]bool{
	"pcscf": {"ue_acc": true, "ue_access": true, "ue_dev": true, "ue_imei": true, "wifi_bad_apn": true},
}

var rtpCommands = map[string]bool{"ping": true, "statistics": true, "list": true}

// kamRPCDir holds the sockets Kamailio replies to. It must be reachable by
// the kamailio user, unlike the agent's own runtime directory.
const kamRPCDir = "/run/easyims-kamrpc"

var dgramSocketRe = regexp.MustCompile(`(?m)^\s*modparam\(\s*"jsonrpcs"\s*,\s*"dgram_socket"\s*,\s*"([^"]+)"\s*\)`)

// kamSocket finds a role's jsonrpcs datagram socket in its configuration.
func kamSocket(role string) (string, error) {
	cfg := fmt.Sprintf("/etc/kamailio_%s/kamailio_%s.cfg", role, role)
	b, err := os.ReadFile(cfg)
	if err != nil {
		return "", err
	}
	m := dgramSocketRe.FindSubmatch(b)
	if m == nil {
		return "", fmt.Errorf("%s doesn't enable the jsonrpcs datagram socket", cfg)
	}
	p := strings.TrimPrefix(string(m[1]), "unixs:")
	p = strings.TrimPrefix(p, "unix:")
	if !strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("%s: jsonrpcs dgram_socket %q is not a unix socket path", cfg, p)
	}
	return filepath.Clean(p), nil
}

func (s *Server) kamRPC(ctx context.Context, req agentapi.KamailioRPCRequest) (json.RawMessage, error) {
	if !kamRoles[req.Role] {
		return nil, badReq{fmt.Errorf("unknown role %q", req.Role)}
	}
	if !kamMethods[req.Method] {
		return nil, badReq{fmt.Errorf("method %q is not allowed", req.Method)}
	}
	for _, p := range req.Params {
		switch p.(type) {
		case string, float64, bool:
		default:
			return nil, badReq{errors.New("params must be strings, numbers or booleans")}
		}
	}
	if req.Method == "htable.dump" {
		name, _ := firstParam(req.Params).(string)
		if len(req.Params) != 1 || !kamTables[req.Role][name] {
			return nil, badReq{fmt.Errorf("htable %q of the %s may not be read", name, req.Role)}
		}
	}
	return s.kamCall(ctx, req.Role, req.Method, req.Params)
}

func firstParam(ps []any) any {
	if len(ps) == 0 {
		return nil
	}
	return ps[0]
}

// kamCall sends one JSON-RPC request to a role's jsonrpcs datagram socket.
// Callers validate the role, method and parameters.
func (s *Server) kamCall(ctx context.Context, role, method string, params []any) (json.RawMessage, error) {
	req := agentapi.KamailioRPCRequest{Role: role, Method: method, Params: params}
	sock, err := kamSocket(req.Role)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(kamRPCDir, 0o711); err != nil {
		return nil, err
	}
	_ = os.Chmod(kamRPCDir, 0o711)
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	local := filepath.Join(kamRPCDir, "r-"+hex.EncodeToString(rnd[:])+".sock")
	conn, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: local, Net: "unixgram"})
	if err != nil {
		return nil, err
	}
	defer os.Remove(local)
	defer conn.Close()
	if err := os.Chmod(local, 0o666); err != nil {
		return nil, err
	}
	if params == nil {
		params = []any{}
	}
	msg, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": req.Method, "params": params, "id": 1})
	deadline := time.Now().Add(3 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	if _, err := conn.WriteToUnix(msg, &net.UnixAddr{Name: sock, Net: "unixgram"}); err != nil {
		return nil, fmt.Errorf("kamailio_%s is not answering on %s: %w", req.Role, sock, err)
	}
	buf := make([]byte, 1<<20)
	n, _, err := conn.ReadFromUnix(buf)
	if err != nil {
		return nil, fmt.Errorf("kamailio_%s: no reply: %w", req.Role, err)
	}
	var resp struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(buf[:n], &resp); err != nil {
		return nil, fmt.Errorf("kamailio_%s: unreadable reply: %w", req.Role, err)
	}
	if resp.Error != nil {
		return nil, fmt.Errorf("kamailio_%s: %s: %d %s", req.Role, req.Method, resp.Error.Code, resp.Error.Message)
	}
	return resp.Result, nil
}

var listenNGRe = regexp.MustCompile(`(?m)^\s*listen-ng\s*=\s*(\S+)`)

// rtpNGAddr finds rtpengine's ng control address in its configuration.
func rtpNGAddr() (string, error) {
	b, err := os.ReadFile("/etc/rtpengine/rtpengine.conf")
	if err != nil {
		return "", err
	}
	m := listenNGRe.FindSubmatch(b)
	if m == nil {
		return "", errors.New("rtpengine.conf has no listen-ng")
	}
	v := string(m[1])
	if _, err := strconv.Atoi(v); err == nil {
		return net.JoinHostPort("127.0.0.1", v), nil
	}
	host, port, err := net.SplitHostPort(v)
	if err != nil {
		return "", fmt.Errorf("listen-ng %q: %w", v, err)
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port), nil
}

func (s *Server) rtpNG(ctx context.Context, req agentapi.RtpengineRequest) (json.RawMessage, error) {
	if !rtpCommands[req.Command] {
		return nil, badReq{fmt.Errorf("command %q is not allowed", req.Command)}
	}
	addr, err := rtpNGAddr()
	if err != nil {
		return nil, err
	}
	d := net.Dialer{Timeout: 3 * time.Second}
	conn, err := d.DialContext(ctx, "udp", addr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	cookie := hex.EncodeToString(rnd[:])
	body := map[string]any{"command": req.Command}
	if req.Command == "list" {
		body["limit"] = "100"
	}
	if _, err := conn.Write(append([]byte(cookie+" "), bencode(body)...)); err != nil {
		return nil, err
	}
	buf := make([]byte, 1<<20)
	n, err := conn.Read(buf)
	if err != nil {
		return nil, fmt.Errorf("rtpengine is not answering on %s: %w", addr, err)
	}
	reply := buf[:n]
	if !bytes.HasPrefix(reply, []byte(cookie+" ")) {
		return nil, errors.New("rtpengine: reply for another request")
	}
	v, _, err := bdecode(reply[len(cookie)+1:])
	if err != nil {
		return nil, fmt.Errorf("rtpengine: unreadable reply: %w", err)
	}
	if m, ok := v.(map[string]any); ok && m["result"] == "error" {
		return nil, fmt.Errorf("rtpengine: %v", m["error-reason"])
	}
	return json.Marshal(v)
}

func (s *Server) handleKamRPC(w http.ResponseWriter, r *http.Request) {
	var req agentapi.KamailioRPCRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	res, err := s.kamRPC(r.Context(), req)
	s.writeRPC(w, res, err)
}

func (s *Server) handleRtpNG(w http.ResponseWriter, r *http.Request) {
	var req agentapi.RtpengineRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	res, err := s.rtpNG(r.Context(), req)
	s.writeRPC(w, res, err)
}

func (s *Server) writeRPC(w http.ResponseWriter, res json.RawMessage, err error) {
	if err != nil {
		var be badReq
		if errors.As(err, &be) {
			writeErr(w, http.StatusUnprocessableEntity, "bad_request", err)
			return
		}
		writeErr(w, http.StatusBadGateway, "unavailable", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(res)
}
