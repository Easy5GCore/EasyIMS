package ims

import "fmt"

// Video is how video calls are treated (ADR-0038). Video is allowed by
// default, so a site saved before this setting existed behaves as it did.
type Video struct {
	// Block makes the P-CSCF's media relay take every video stream out of
	// the SDP in both directions: the call (or the re-INVITE that would add
	// video) goes on as audio only and the other party sees the video
	// stream refused (port 0). Audio is never touched.
	Block bool `json:"block" required:"false" doc:"Refuse video calls: every video stream in an offer is declined (port 0) and the call continues as audio only. Off by default (video passes as the phones negotiate it)"`
	// MaxKbps caps the bandwidth the P-CSCF asks the 5G core to reserve for
	// a video stream (the 5QI 2 flow in the N5 media component). 0 uses what
	// the phones' SDP asks for (b=AS). Rx (4G) takes the bandwidth from the
	// SDP inside the ims_qos module, so the cap does not reach it.
	MaxKbps int `json:"max_kbps" required:"false" doc:"Most bandwidth, in kbit/s, the P-CSCF asks the 5G core to reserve for one video stream (5QI 2, N5 only). 0 means the phones' own request (b=AS) is used"`
}

// Limits of the video bandwidth cap, kbit/s.
const (
	VideoMaxKbpsLimit = 20000
	VideoMinKbps      = 64
)

func (v *Video) normalize() {
	if v.MaxKbps < 0 {
		v.MaxKbps = 0
	}
}

// VideoProblem prefixes the video section's validation problems.
const VideoProblem = "Video calls: "

func (v Video) validate() []error {
	var errs []error
	if v.MaxKbps != 0 && (v.MaxKbps < VideoMinKbps || v.MaxKbps > VideoMaxKbpsLimit) {
		errs = append(errs, fmt.Errorf(VideoProblem+"the bandwidth cap must be 0 (none) or %d-%d kbit/s", VideoMinKbps, VideoMaxKbpsLimit))
	}
	return errs
}
