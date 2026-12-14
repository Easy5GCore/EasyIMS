package daemon

import (
	"bytes"
	"context"
	"errors"
	"strings"

	"github.com/paulmataruso/easyims/internal/mmtel/engine"
	"github.com/paulmataruso/easyims/internal/mmtel/simservs"
	"github.com/paulmataruso/easyims/internal/mmtel/store"
	"github.com/paulmataruso/easyims/internal/mmtel/xcap"
)

// feature carries out a dialled change code (ADR-0029 Q5): it changes the
// caller's services as a Ut request would (same checks, recorded in the
// history as a dialled code) and sets the answer that ends the call, or,
// with spoken confirmations on, the recordings the conference focus plays
// (d.Prompt). The engine has already refused malformed codes (d.Code set).
func (s *Server) feature(ctx context.Context, req engine.Request, d *engine.Decision) {
	result := "refused"
	// target is the forwarding number to read back after a change.
	var target string
	defer func() { s.m.inc("easyims_mmtel_feature_codes_total", "feature", d.Feature, "result", result) }()
	defer func() {
		if s.cfg.Announce.Enabled {
			d.Prompt = s.cfg.Announce.prompt(d, result, target)
		}
	}()
	if d.Code != 0 {
		return
	}
	refuse := func(code int, why string) { d.Code, d.Reason = code, why }
	rec, ok, err := s.resolve(ctx, req.Served, true)
	if err != nil {
		s.log.Error("feature code: lookup", "served", req.Served, "err", err)
		refuse(480, "Try again later")
		result = "error"
		return
	}
	if !ok {
		refuse(404, "No service settings for this subscriber")
		return
	}
	code := s.ecfg.FeatureCodes[d.Feature]
	for range 3 {
		doc, err := simservs.ParseDocument(rec.Doc)
		if err != nil {
			s.log.Error("feature code: stored document does not parse", "imsi", rec.IMSI, "err", err)
			refuse(480, "Try again later")
			result = "error"
			return
		}
		old := simservs.FormOf(doc)
		f, dnd, why := changeFor(old, rec.DND, d.Feature, d.Number)
		if why != "" {
			code := 403
			if strings.HasPrefix(why, "Dial") {
				code = 484
			}
			refuse(code, why)
			return
		}
		nd, err := simservs.ApplyForm(doc, f)
		if err == nil {
			err = simservs.Check(nd, doc, s.cfg.PolicyFor(rec.MSISDN, req.Served, rec.IMSI))
		}
		if err != nil {
			why := err.Error()
			var ce *simservs.CheckError
			if errors.As(err, &ce) {
				why = ce.Phrase
			}
			// `rule "call-diversion-busy": calls cannot …` → "Calls cannot …"
			if i := strings.Index(why, ": "); strings.HasPrefix(why, "rule ") && i > 0 {
				why = why[i+2:]
			}
			refuse(403, sipPhrase(why))
			return
		}
		xcap.Indent(nd)
		out := xcap.MarshalDocument(nd)
		target = forwardTarget(f, d.Feature)
		if bytes.Equal(out, rec.Doc) && dnd == rec.DND {
			d.Code, d.Reason = s.ecfg.FeatureAnswer, featureDone(d.Feature)
			result = "unchanged"
			return
		}
		var parts []string
		if !bytes.Equal(out, rec.Doc) {
			parts = append(parts, simservs.DescribeChange(old, simservs.FormOf(nd)))
		}
		if dnd != rec.DND {
			parts = append(parts, "Do Not Disturb "+map[bool]string{true: "on", false: "off"}[dnd])
		}
		summary := strings.Join(parts, ", ")
		_, err = s.be.Put(ctx, store.Change{IMSI: rec.IMSI, Doc: out, DND: dnd, Expect: rec.Version,
			Source: store.SourceCode, Actor: actorOf(req.Served), Summary: summary + " (dialled " + code + ")"})
		if errors.Is(err, store.ErrConflict) {
			if rec, err = s.be.Get(ctx, rec.IMSI); err == nil {
				continue
			}
		}
		if err != nil {
			s.log.Error("feature code: store", "imsi", rec.IMSI, "err", err)
			refuse(480, "Try again later")
			result = "error"
			return
		}
		s.log.Info("feature code", "imsi", rec.IMSI, "feature", d.Feature, "change", summary)
		d.Code, d.Reason = s.ecfg.FeatureAnswer, featureDone(d.Feature)
		result = "changed"
		return
	}
	refuse(480, "Try again later")
	result = "error"
}

// changeFor applies a change code to the form. why says, in a SIP
// reason phrase, why it cannot be made.
func changeFor(f simservs.Form, dnd bool, feature, number string) (simservs.Form, bool, string) {
	has := func(svc string) bool {
		for _, p := range f.Provisioned {
			if p == svc {
				return true
			}
		}
		return false
	}
	forward := func(fw *simservs.Forward, on bool) string {
		if !has(simservs.CDIV) {
			return "Call forwarding is not provided"
		}
		if !on {
			fw.Active = false
			return ""
		}
		if number != "" {
			fw.Target = number
		}
		if strings.TrimSpace(fw.Target) == "" {
			return whyDialTarget
		}
		fw.Active, f.CDIVActive = true, true
		return ""
	}
	var why string
	switch feature {
	case engine.FeatureCFUOn, engine.FeatureCFUOff:
		why = forward(&f.CFU, feature == engine.FeatureCFUOn)
	case engine.FeatureCFBOn, engine.FeatureCFBOff:
		why = forward(&f.CFB, feature == engine.FeatureCFBOn)
	case engine.FeatureCFNROn, engine.FeatureCFNROff:
		why = forward(&f.CFNR, feature == engine.FeatureCFNROn)
	case engine.FeatureACROn, engine.FeatureACROff:
		if !has(simservs.ICB) {
			return f, dnd, "Anonymous call rejection is not provided"
		}
		f.ACR = feature == engine.FeatureACROn
		if f.ACR {
			f.ICBActive = true
		}
	case engine.FeatureDNDOn:
		dnd = true
	case engine.FeatureDNDOff:
		dnd = false
	default:
		why = "Not a change code"
	}
	return f, dnd, why
}

// whyDialTarget refuses a forwarding code without a number when there is
// no earlier target to turn on again.
const whyDialTarget = "Dial the number to forward to after the code"

// forwardTarget is the target of the forwarding a change code turned on.
func forwardTarget(f simservs.Form, feature string) string {
	switch feature {
	case engine.FeatureCFUOn:
		return f.CFU.Target
	case engine.FeatureCFBOn:
		return f.CFB.Target
	case engine.FeatureCFNROn:
		return f.CFNR.Target
	}
	return ""
}

// featureDone is the reason phrase of a change code's answer.
func featureDone(feature string) string {
	return map[string]string{
		engine.FeatureCFUOn: "Call forwarding on", engine.FeatureCFUOff: "Call forwarding off",
		engine.FeatureCFBOn: "Forwarding when busy on", engine.FeatureCFBOff: "Forwarding when busy off",
		engine.FeatureCFNROn: "Forwarding on no answer on", engine.FeatureCFNROff: "Forwarding on no answer off",
		engine.FeatureDNDOn: "Do not disturb on", engine.FeatureDNDOff: "Do not disturb off",
		engine.FeatureACROn: "Anonymous call rejection on", engine.FeatureACROff: "Anonymous call rejection off",
	}[feature]
}

// sipPhrase makes a message safe as a SIP reason phrase.
func sipPhrase(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' {
			return -1
		}
		return r
	}, s)
	if len(s) > 80 {
		s = s[:80]
	}
	if s == "" {
		return "Forbidden"
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// actorOf is the caller's identity as the history shows it: the number,
// else the URI without parameters.
func actorOf(served string) string {
	served = strings.Trim(strings.TrimSpace(served), "<>")
	if n := simservs.TargetNumber(served); n != "" {
		return n
	}
	if i := strings.IndexByte(served, ';'); i >= 0 {
		served = served[:i]
	}
	return served
}
