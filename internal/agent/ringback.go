package agent

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/tones"
)

// handleRingback writes the ringback tone of a tone zone (the S-CSCF has
// rtpengine play it to a caller while the called phone rings).
func (s *Server) handleRingback(w http.ResponseWriter, r *http.Request) {
	var req agentapi.RingbackRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	res, err := writeRingback(agentapi.RingbackFile, req.Zone)
	if err == nil {
		res.NoEncoder = rtpengineNoEncoder(r.Context())
		res.RtpengineStale = rtpengineStaleLib(rtpengineMaps())
	}
	if err != nil {
		if !tones.Has(req.Zone) {
			writeErr(w, http.StatusUnprocessableEntity, "bad_request", err)
			return
		}
		writeErr(w, http.StatusInternalServerError, "write_failed", err)
		return
	}
	writeJSON(w, res)
}

// writeRingback renders the zone's tone and replaces path with it (through a
// temporary file, so rtpengine never reads half a file) unless it already
// holds it. The file is world-readable: rtpengine runs as its own user.
func writeRingback(path, zone string) (*agentapi.RingbackResponse, error) {
	wav, err := tones.WAV(zone)
	if err != nil {
		return nil, err
	}
	res := &agentapi.RingbackResponse{Path: path, Bytes: len(wav)}
	if cur, err := os.ReadFile(path); err == nil && bytes.Equal(cur, wav) {
		return res, nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(dir, ".ringback-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(wav); err != nil {
		tmp.Close()
		return nil, err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return nil, fmt.Errorf("install the ringback tone: %w", err)
	}
	res.Changed = true
	return res, nil
}

// rtpengineNoEncoder runs "rtpengine --codecs" and names the phone codecs it
// cannot encode (nil when it cannot tell).
func rtpengineNoEncoder(ctx context.Context) []string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "rtpengine", "--codecs").Output()
	if err != nil {
		return nil
	}
	return parseNoEncoder(string(out))
}

// parseNoEncoder reads the output of "rtpengine --codecs": lines such as
// "AMR-WB: supported for decoding only". EVS is left out: no package gives
// rtpengine an EVS encoder, so it is not something the host can be missing.
func parseNoEncoder(out string) []string {
	var missing []string
	for _, l := range strings.Split(out, "\n") {
		name, state, ok := strings.Cut(strings.TrimSpace(l), ":")
		if !ok {
			continue
		}
		name, state = strings.TrimSpace(name), strings.TrimSpace(state)
		if (name == "AMR" || name == "AMR-WB") && state != "fully supported" {
			missing = append(missing, name)
		}
	}
	return missing
}

// rtpengineMaps is the memory map of the running rtpengine ("" when it does not run).
func rtpengineMaps() string {
	pid, err := os.ReadFile("/run/rtpengine/rtpengine-daemon.pid")
	if err != nil {
		return ""
	}
	b, err := os.ReadFile("/proc/" + strings.TrimSpace(string(pid)) + "/maps")
	if err != nil {
		return ""
	}
	return string(b)
}

// rtpengineStaleLib reports whether the running rtpengine still uses a
// libavcodec that has since been replaced on disk (a package swapped it):
// it keeps the old one's codecs until it restarts.
func rtpengineStaleLib(maps string) bool {
	for _, l := range strings.Split(maps, "\n") {
		if strings.Contains(l, "libavcodec") && strings.HasSuffix(strings.TrimSpace(l), "(deleted)") {
			return true
		}
	}
	return false
}
