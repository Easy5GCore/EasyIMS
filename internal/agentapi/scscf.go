package agentapi

import (
	"context"
	"net/http"
)

// SCSCFDeactivateRequest names a public identity whose registration the
// S-CSCF ends with the reg-event "deactivated" (regscscf.deactivate_impu,
// packaging/kamailio patch 0011).
type SCSCFDeactivateRequest struct {
	IMPU string `json:"impu"`
}

// SCSCFDeactivateResponse says what the S-CSCF did.
type SCSCFDeactivateResponse struct {
	IMPU string `json:"impu"`
	// Registered is false when the S-CSCF holds no registration of the IMPU.
	Registered bool `json:"registered"`
	// Contacts is how many bindings were ended.
	Contacts int `json:"contacts"`
}

// SCSCFDeactivate ends a public identity's registration at the S-CSCF.
func (c *Client) SCSCFDeactivate(ctx context.Context, impu string) (*SCSCFDeactivateResponse, error) {
	var out SCSCFDeactivateResponse
	return &out, c.do(ctx, http.MethodPost, "/v1/ims/scscf-deactivate", SCSCFDeactivateRequest{IMPU: impu}, &out)
}
