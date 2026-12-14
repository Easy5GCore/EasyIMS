package agentapi

import (
	"context"
	"io"
	"net/http"
	"net/url"
)

// VoicemailMessage is one message in a mailbox (app_voicemail's file
// storage: msgNNNN.txt beside the recording).
type VoicemailMessage struct {
	Folder string `json:"folder" doc:"INBOX (new), Urgent, Old (heard), Work, Family or Friends"`
	ID     string `json:"id" doc:"The message's file name in its folder (msg0000)"`
	MsgID  string `json:"msg_id,omitempty" doc:"app_voicemail's message id"`
	// Time is when the message was left (Unix seconds).
	Time     int64  `json:"time"`
	Duration int    `json:"duration" doc:"Seconds"`
	CallerID string `json:"caller_id,omitempty" doc:"The caller, as app_voicemail recorded it"`
	Urgent   bool   `json:"urgent"`
	Size     int64  `json:"size" doc:"Bytes of the recording"`
}

// VoicemailCounts are a mailbox's message counts.
type VoicemailCounts struct {
	New    int `json:"new"`
	Old    int `json:"old"`
	Urgent int `json:"urgent"`
}

// VoicemailBox is a mailbox's messages.
type VoicemailBox struct {
	Mailbox  string             `json:"mailbox"`
	Exists   bool               `json:"exists" doc:"The mailbox directory exists (a mailbox gets one at its first message or greeting)"`
	Messages []VoicemailMessage `json:"messages"`
	Counts   VoicemailCounts    `json:"counts"`
	Greeting []string           `json:"greetings" doc:"Recorded greetings: unavail, busy, greet (name), temp"`
}

// VoicemailRequest names a mailbox, and for some operations a message.
type VoicemailRequest struct {
	Mailbox string `json:"mailbox"`
	Folder  string `json:"folder,omitempty"`
	ID      string `json:"id,omitempty"`
	// To is the new mailbox number (rename).
	To string `json:"to,omitempty"`
	// Days is the retention of heard messages (sweep).
	Days int `json:"days,omitempty"`
}

// VoicemailSweep is what a retention sweep deleted.
type VoicemailSweep struct {
	Deleted int                        `json:"deleted"`
	Changed map[string]VoicemailCounts `json:"changed"`
}

// VoicemailMessages lists a mailbox's messages.
func (c *Client) VoicemailMessages(ctx context.Context, mailbox string) (*VoicemailBox, error) {
	var out VoicemailBox
	return &out, c.do(ctx, http.MethodPost, "/v1/voicemail/messages", VoicemailRequest{Mailbox: mailbox}, &out)
}

// VoicemailDelete deletes one message and returns the new counts.
func (c *Client) VoicemailDelete(ctx context.Context, mailbox, folder, id string) (*VoicemailCounts, error) {
	var out VoicemailCounts
	return &out, c.do(ctx, http.MethodPost, "/v1/voicemail/delete", VoicemailRequest{Mailbox: mailbox, Folder: folder, ID: id}, &out)
}

// VoicemailRename moves a mailbox to a new number (the subscriber's MSISDN
// changed).
func (c *Client) VoicemailRename(ctx context.Context, from, to string) error {
	return c.do(ctx, http.MethodPost, "/v1/voicemail/rename", VoicemailRequest{Mailbox: from, To: to}, nil)
}

// VoicemailPurge deletes a mailbox's messages and greetings.
func (c *Client) VoicemailPurge(ctx context.Context, mailbox string) error {
	return c.do(ctx, http.MethodPost, "/v1/voicemail/purge", VoicemailRequest{Mailbox: mailbox}, nil)
}

// VoicemailSweep deletes heard messages older than days.
func (c *Client) VoicemailSweep(ctx context.Context, days int) (*VoicemailSweep, error) {
	var out VoicemailSweep
	return &out, c.do(ctx, http.MethodPost, "/v1/voicemail/sweep", VoicemailRequest{Days: days}, &out)
}

// VoicemailAudio streams a message's recording (WAV).
func (c *Client) VoicemailAudio(ctx context.Context, mailbox, folder, id string) (io.ReadCloser, int64, error) {
	q := url.Values{"mailbox": {mailbox}, "folder": {folder}, "id": {id}}
	resp, err := c.get(ctx, "/v1/voicemail/audio?"+q.Encode())
	if err != nil {
		return nil, 0, err
	}
	return resp.Body, resp.ContentLength, nil
}
