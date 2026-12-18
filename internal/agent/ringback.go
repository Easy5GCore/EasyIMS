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
// "AMR-WB: supported for decoding only".
func parseNoEncoder(out string) []string {
	var missing []string
	for _, l := range strings.Split(out, "\n") {
		name, state, ok := strings.Cut(strings.TrimSpace(l), ":")
		if !ok {
			continue
		}
		name, state = strings.TrimSpace(name), strings.TrimSpace(state)
		if (name == "AMR" || name == "AMR-WB" || name == "EVS") && state != "fully supported" {
			missing = append(missing, name)
		}
	}
	return missing
}
