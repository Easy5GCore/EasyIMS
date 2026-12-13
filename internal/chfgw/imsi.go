package chfgw

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	dia "github.com/paulmataruso/easyims/internal/diameter"
)

// IMSI lookup (chf.subscriber_id imsi with chf.imsi_lookup): a CHF that
// knows subscribers only by IMSI (free5GC) gets one even when the CCR
// names the subscriber by number, as the S-CSCF and the SMSC do. The HSS
// (pyHSS) has both: its REST API answers an MSISDN with the IMS
// subscriber, whose imsi is the one the packet core uses.

const (
	imsiKnownTTL   = 10 * time.Minute
	imsiUnknownTTL = time.Minute
	imsiTimeout    = time.Second
	imsiCacheMax   = 100000
)

// errIMSIUnknown: the HSS has no subscriber with the number.
var errIMSIUnknown = errors.New("the HSS has no subscriber with this number")

type imsiEntry struct {
	imsi  string // "" for an unknown number
	until time.Time
}

type imsiLookup struct {
	base string
	http *http.Client
	now  func() time.Time

	mu    sync.Mutex
	cache map[string]imsiEntry
}

func newIMSILookup(base string) *imsiLookup {
	return &imsiLookup{
		base:  strings.TrimRight(base, "/"),
		http:  &http.Client{Timeout: imsiTimeout},
		now:   time.Now,
		cache: map[string]imsiEntry{},
	}
}

// lookup returns the IMSI (digits) of the subscriber with MSISDN digits.
func (l *imsiLookup) lookup(ctx context.Context, msisdn string) (string, error) {
	now := l.now()
	l.mu.Lock()
	e, ok := l.cache[msisdn]
	l.mu.Unlock()
	if ok && now.Before(e.until) {
		if e.imsi == "" {
			return "", errIMSIUnknown
		}
		return e.imsi, nil
	}
	imsi, err := l.fetch(ctx, msisdn)
	switch {
	case err == nil:
		l.put(msisdn, imsiEntry{imsi: imsi, until: now.Add(imsiKnownTTL)})
	case errors.Is(err, errIMSIUnknown):
		l.put(msisdn, imsiEntry{until: now.Add(imsiUnknownTTL)})
	}
	return imsi, err
}

func (l *imsiLookup) put(msisdn string, e imsiEntry) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.cache) >= imsiCacheMax {
		l.cache = map[string]imsiEntry{}
	}
	l.cache[msisdn] = e
}

func (l *imsiLookup) fetch(ctx context.Context, msisdn string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, imsiTimeout)
	defer cancel()
	u := l.base + "/ims_subscriber/ims_subscriber_msisdn/" + url.PathEscape(msisdn)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := l.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("IMSI lookup: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusBadRequest:
		// pyHSS answers 400 when no IMS subscriber has the number.
		return "", errIMSIUnknown
	default:
		return "", fmt.Errorf("IMSI lookup: the HSS answered %d", resp.StatusCode)
	}
	var sub struct {
		IMSI json.RawMessage `json:"imsi"`
	}
	if err := json.Unmarshal(body, &sub); err != nil {
		return "", fmt.Errorf("IMSI lookup: unreadable answer: %w", err)
	}
	imsi := strings.Trim(strings.TrimSpace(string(sub.IMSI)), `"`)
	if !isDigits(imsi, 5, 15) {
		return "", errIMSIUnknown
	}
	return imsi, nil
}

// chargedSubscriber is the CCR's subscriber as the CHF is to see it
// (chf.subscriber_id). A failure is the answer to give: 5030 when nobody
// can be charged, 3002 when the HSS can't be asked.
func (s *server) chargedSubscriber(ctx context.Context, cr *creditRequest) (subscriber, *answer) {
	sub, ok := pickSubscriber(cr.Subscriptions)
	if !ok {
		return sub, &answer{ResultCode: dia.ResultUserUnknown, Reason: "no MSISDN or IMSI in Subscription-Id"}
	}
	if s.cfg.CHF.SubscriberID != "imsi" {
		return sub, nil
	}
	if sub.IMSI == "" && sub.GPSI != "" && s.imsi != nil {
		imsi, err := s.imsi.lookup(ctx, strings.TrimPrefix(sub.GPSI, "msisdn-"))
		switch {
		case errors.Is(err, errIMSIUnknown):
			return sub, &answer{ResultCode: dia.ResultUserUnknown, Reason: "IMSI lookup: " + err.Error()}
		case err != nil:
			return sub, &answer{ResultCode: dia.ResultUnableToDeliver, Reason: err.Error()}
		}
		sub.IMSI = "imsi-" + imsi
	}
	if sub.IMSI != "" {
		sub.ID = sub.IMSI
	}
	return sub, nil
}
