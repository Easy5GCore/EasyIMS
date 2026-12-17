package ims

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/paulmataruso/easyims/internal/mm1"
	"github.com/paulmataruso/easyims/internal/mms"
)

// MM1Status reads easyims-mm1's status on its control listener.
func MM1Status(ctx context.Context, m MMS) (mm1.FrontStatus, error) {
	var st mm1.FrontStatus
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://%s:%d/status", MMSCAPIAddr, m.ControlPort), nil)
	if err != nil {
		return st, err
	}
	resp, err := (&http.Client{Timeout: 4 * time.Second}).Do(req)
	if err != nil {
		return st, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return st, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&st)
	return st, err
}

// mmsHealth reads the MMSC and the MMS phone gateway (MM1): messages waiting, the SMPP
// link to the SMSC, and what the front accepted and refused.
func mmsHealth(ctx context.Context, m MMS, f *NFHealth) {
	c := mms.NewClient(m.APIPort)
	if st, err := c.Status(ctx); err != nil {
		f.Problems = append(f.Problems, "MMSC API: "+err.Error())
	} else {
		waiting := st.Counts["queued"] + st.Counts["delivering"]
		tone := ""
		if waiting > 0 {
			tone = "warn"
		}
		f.Metrics = append(f.Metrics,
			Metric{Label: "Waiting to be fetched", Value: strconv.Itoa(waiting), Tone: tone},
			Metric{Label: "Delivered", Value: strconv.Itoa(st.Counts["delivered"])},
			Metric{Label: "Expired or rejected", Value: strconv.Itoa(st.Counts["expired"] + st.Counts["rejected"] + st.Counts["unreachable"])})
		if f.Version == "" && st.Version != "" {
			f.Version = "VectorCore MMSC " + st.Version
		}
	}
	if us, err := c.Upstreams(ctx); err == nil {
		bound := false
		for _, u := range us {
			if u.Name == MMSCUpstream && u.State == "bound" {
				bound = true
			}
		}
		if !bound {
			f.Problems = append(f.Problems, "the MMSC is not bound to the SMSC over SMPP: notifications can't be sent")
		}
	}
	st, err := MM1Status(ctx, m)
	if err != nil {
		f.Problems = append(f.Problems, "easyims-mm1 is not answering: "+err.Error())
		return
	}
	f.Metrics = append(f.Metrics,
		Metric{Label: "Sent by phones", Value: strconv.FormatUint(st.Accepted, 10)},
		Metric{Label: "Refused", Value: strconv.FormatUint(st.Refused, 10)})
	if st.UpstreamError != "" && st.UpstreamAt != nil && time.Since(*st.UpstreamAt) < 5*time.Minute {
		f.Problems = append(f.Problems, "easyims-mm1 can't reach the MMSC: "+st.UpstreamError)
	}
}
