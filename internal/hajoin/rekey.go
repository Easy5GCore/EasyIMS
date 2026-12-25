package hajoin

import "time"

// The messages of the pair-link key rotation (internal/hapair rekey): sent by
// the node that runs it to the other node, authenticated with a key derived
// from the pair key. They carry public keys only.

// RekeyMsg is one message from the node that runs the rotation.
type RekeyMsg struct {
	Op    string    `json:"op"`
	ID    string    `json:"id"`
	From  string    `json:"from"`
	Nonce string    `json:"nonce"`
	At    time.Time `json:"at"`
	// RotatePeer (prepare): the receiver makes a new key too.
	RotatePeer bool `json:"rotate_peer,omitempty"`
	// SenderKey (prepare): the sender's new public key ("" keeps its key).
	SenderKey string `json:"sender_key,omitempty"`
	// ApplyInMS (commit): the receiver switches after this long, so both
	// nodes change at about the same moment.
	ApplyInMS int    `json:"apply_in_ms,omitempty"`
	MAC       string `json:"mac"`
}

// RekeyReply answers a message.
type RekeyReply struct {
	ID    string `json:"id"`
	Op    string `json:"op"`
	Nonce string `json:"nonce"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	// NewKey (prepare): the receiver's public key after the rotation (its
	// current one when it keeps its key).
	NewKey string `json:"new_key,omitempty"`
	MAC    string `json:"mac"`
}
