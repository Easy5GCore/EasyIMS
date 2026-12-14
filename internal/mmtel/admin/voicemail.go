package admin

import (
	"context"
	"errors"
	"fmt"

	"github.com/paulmataruso/easyims/internal/mmtel/store"
)

// VoicemailStore is what voicemail (ADR-0033) needs from the mmtel
// database; the real store has it.
type VoicemailStore interface {
	Mailbox(ctx context.Context, imsi string) (store.Mailbox, error)
	Mailboxes(ctx context.Context) ([]store.Mailbox, error)
	PutMailbox(ctx context.Context, c store.MailboxSettings) (store.Mailbox, error)
	SetPIN(ctx context.Context, imsi, hash, actor string) error
	MWISubs(ctx context.Context, imsi string) ([]store.MWISub, error)
	DeleteMailbox(ctx context.Context, imsi string) error
}

func (s *Service) vmStore(ctx context.Context) (VoicemailStore, error) {
	st, err := s.open(ctx)
	if err != nil {
		return nil, err
	}
	vs, ok := st.(VoicemailStore)
	if !ok {
		return nil, errors.New("this store has no voicemail")
	}
	return vs, nil
}

// Mailbox returns a subscriber's mailbox; ok is false when it has none
// yet (m then holds the defaults a new one gets: off, all conditions).
func (s *Service) Mailbox(ctx context.Context, imsi, msisdn string) (m store.Mailbox, ok bool, err error) {
	vs, err := s.vmStore(ctx)
	if err != nil {
		return m, false, err
	}
	m, err = vs.Mailbox(ctx, imsi)
	if errors.Is(err, store.ErrNotFound) {
		return store.Mailbox{IMSI: imsi, MSISDN: digits(msisdn), OnBusy: true, OnNoAnswer: true, OnUnreachable: true}, false, nil
	}
	return m, err == nil, err
}

// Mailboxes lists every mailbox.
func (s *Service) Mailboxes(ctx context.Context) ([]store.Mailbox, error) {
	vs, err := s.vmStore(ctx)
	if err != nil {
		return nil, err
	}
	return vs.Mailboxes(ctx)
}

// PutMailbox creates or changes a mailbox.
func (s *Service) PutMailbox(ctx context.Context, c store.MailboxSettings) (store.Mailbox, error) {
	vs, err := s.vmStore(ctx)
	if err != nil {
		return store.Mailbox{}, err
	}
	c.MSISDN = digits(c.MSISDN)
	if c.MSISDN == "" {
		return store.Mailbox{}, invalid(fmt.Errorf("the subscriber has no number (MSISDN): a mailbox is numbered by it"))
	}
	return vs.PutMailbox(ctx, c)
}

// SetMailboxPIN stores a PIN hash ("" removes the PIN).
func (s *Service) SetMailboxPIN(ctx context.Context, imsi, hash, actor string) error {
	vs, err := s.vmStore(ctx)
	if err != nil {
		return err
	}
	err = vs.SetPIN(ctx, imsi, hash, actor)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("%w: the subscriber has no mailbox yet", ErrNotFound)
	}
	return err
}

// MWISubscriptions lists a subscriber's message-waiting subscriptions.
func (s *Service) MWISubscriptions(ctx context.Context, imsi string) ([]store.MWISub, error) {
	vs, err := s.vmStore(ctx)
	if err != nil {
		return nil, err
	}
	return vs.MWISubs(ctx, imsi)
}
