package daemon

import (
	"strings"

	"github.com/paulmataruso/easyims/internal/mmtel/engine"
	"github.com/paulmataruso/easyims/internal/mmtel/simservs"
)

// prompt is what the conference focus says to a change code's caller:
// Asterisk sound names joined with & (Playback's form). After a change (or
// a code that changed nothing because it was already so) it is the
// feature's own message, then, for forwarding with read-back on, the
// "number" message and the target digit by digit (Asterisk's digits/N and
// letters/plus). A refusal says why. "" leaves the call to end with its SIP
// answer (a message left blank).
func (a Announce) prompt(d *engine.Decision, result, target string) string {
	var names []string
	add := func(key string) bool {
		p := strings.TrimSpace(a.Prompts[key])
		if p == "" {
			return false
		}
		names = append(names, p)
		return true
	}
	switch result {
	case "changed", "unchanged":
		if !add(d.Feature) {
			return ""
		}
		if n := simservs.TargetNumber(target); a.ReadBack && n != "" && add(engine.PromptNumber) {
			for _, r := range n {
				if r == '+' {
					names = append(names, "letters/plus")
				} else {
					names = append(names, "digits/"+string(r))
				}
			}
		}
	case "error":
		add(engine.PromptTryLater)
	default:
		add(refusalPrompt(d.Code, d.Reason))
	}
	return strings.Join(names, "&")
}

// refusalPrompt names the message for a refused code from its answer.
func refusalPrompt(code int, why string) string {
	switch {
	case why == engine.WhyDialNumber || why == whyDialTarget:
		return engine.PromptDialNumber
	case why == engine.WhyDialCodeAlone:
		return engine.PromptDialCodeAlone
	case why == engine.WhyNotANumber:
		return engine.PromptBadNumber
	case code == 480:
		return engine.PromptTryLater
	case code == 404, strings.HasSuffix(why, " is not available"), strings.HasSuffix(why, " is not provided"):
		// Off network-wide, not in the subscriber's services, or no
		// service settings at all.
		return engine.PromptNotAvailable
	}
	// The service rules refused the target (an emergency or forbidden
	// number, a SIP URI where only numbers are allowed).
	return engine.PromptNotAllowed
}
