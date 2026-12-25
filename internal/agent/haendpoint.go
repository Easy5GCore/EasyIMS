package agent

import (
	"encoding/hex"
	"errors"
	"net/http"
	"os"

	"github.com/Easy5GCore/EasyCore-HA/ha"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/haendpoint"
)

// pairKeyFile is the pair key (tests point it elsewhere).
var pairKeyFile = ha.PairKeyFile

// handleHAEndpointKey gives the API the key that authenticates the nodes'
// API endpoint records (haendpoint): derived from the pair key, so the pair
// key itself never leaves this process. Not paired: 404 not_paired.
func (s *Server) handleHAEndpointKey(w http.ResponseWriter, _ *http.Request) {
	k, err := ha.LoadPairKey(pairKeyFile)
	if errors.Is(err, os.ErrNotExist) {
		writeErr(w, http.StatusNotFound, "not_paired", errors.New("this node is not part of a high-availability pair"))
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	writeJSON(w, agentapi.HAEndpointKey{Key: hex.EncodeToString(haendpoint.DeriveKey(k))})
}
