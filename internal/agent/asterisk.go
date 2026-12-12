package agent

import (
	"context"
	"errors"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// asteriskCommands are the only PSTN gateway CLI commands the agent runs;
// all of them only read state.
var asteriskCommands = map[string]string{
	"version":       "core show version",
	"uptime":        "core show uptime seconds",
	"channels":      "core show channels count",
	"channels-list": "core show channels concise",
	"registrations": "pjsip show registrations",
	"endpoints":     "pjsip show endpoints",
	"contacts":      "pjsip show contacts",
	"transports":    "pjsip show transports",
	"endpoint":      "pjsip show endpoint ",
	"dialplan":      "dialplan show ",
	"modules":       "module show like ",
}

var asteriskArgRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,40}$`)

// asteriskSecretLineRe matches output lines that could carry a secret.
var asteriskSecretLineRe = regexp.MustCompile(`(?i)password|secret|md5_cred`)

func (s *Server) handleAsterisk(w http.ResponseWriter, r *http.Request) {
	var req agentapi.AsteriskRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	out, err := asteriskCLI(r.Context(), req)
	if err != nil {
		var be badReq
		if errors.As(err, &be) {
			writeErr(w, http.StatusUnprocessableEntity, "bad_request", err)
			return
		}
		writeErr(w, http.StatusBadGateway, "unavailable", err)
		return
	}
	writeJSON(w, agentapi.AsteriskResponse{Output: out})
}

func asteriskCLI(ctx context.Context, req agentapi.AsteriskRequest) (string, error) {
	cmd, ok := asteriskCommands[req.Command]
	if !ok {
		return "", badReq{errors.New("unknown PSTN gateway command")}
	}
	if strings.HasSuffix(cmd, " ") {
		if !asteriskArgRe.MatchString(req.Arg) {
			return "", badReq{errors.New("the object name may use letters, digits, '-' and '_' only")}
		}
		cmd += req.Arg
	} else if req.Arg != "" {
		return "", badReq{errors.New("this command takes no argument")}
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, "asterisk", "-rx", cmd).CombinedOutput()
	if len(b) > 1<<20 {
		b = b[:1<<20]
	}
	var keep []string
	for _, l := range strings.Split(string(b), "\n") {
		if !asteriskSecretLineRe.MatchString(l) {
			keep = append(keep, l)
		}
	}
	out := strings.Join(keep, "\n")
	if err != nil {
		if strings.Contains(out, "Unable to connect to remote asterisk") {
			return "", errors.New("the PSTN gateway is not running")
		}
		return "", errors.New(strings.TrimSpace(firstLines(out, 3)))
	}
	return out, nil
}

func firstLines(s string, n int) string {
	l := strings.SplitN(s, "\n", n+1)
	if len(l) > n {
		l = l[:n]
	}
	return strings.Join(l, "\n")
}
