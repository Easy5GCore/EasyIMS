// Package open5gs reads subscribers from an Open5GS MongoDB, live or from
// a mongodump, so they can be created in the IMS HSS. It only ever reads:
// EasyIMS never writes to the packet core.
package open5gs

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/mongo/readpref"

	"github.com/paulmataruso/easyims/internal/subscribers"
)

// HSS is what the import needs from the subscriber service.
type HSS interface {
	Get(ctx context.Context, imsi string) (*subscribers.Subscriber, error)
	Create(ctx context.Context, in subscribers.Input) (*subscribers.Subscriber, error)
}

// SecretURI is the secret-store name of the saved MongoDB URI.
const SecretURI = "open5gs.mongodb_uri"

// ErrURI means the connection string is unusable.
var ErrURI = errors.New("invalid MongoDB URI")

// Candidate is an Open5GS subscriber as the import shows it (no keys).
type Candidate struct {
	IMSI    string   `json:"imsi"`
	MSISDNs []string `json:"msisdns"`
	// IMS is true when a slice has a session named "ims".
	IMS bool `json:"ims"`
	// KeyType is "opc", "op" or "" (no usable key).
	KeyType string `json:"key_type"`
	InHSS   bool   `json:"in_hss" doc:"Already in the IMS HSS"`
	// Problem says why the subscriber can't be imported, if it can't.
	Problem string `json:"problem,omitempty"`
}

// Scan is the result of reading Open5GS.
type Scan struct {
	Database   string      `json:"database"`
	Candidates []Candidate `json:"candidates"`
}

// RedactURI hides the password in a MongoDB URI.
func RedactURI(uri string) string {
	u, err := url.Parse(uri)
	if err != nil {
		return "mongodb://…"
	}
	if u.User != nil {
		if _, ok := u.User.Password(); ok {
			u.User = url.UserPassword(u.User.Username(), "xxxxx")
		}
	}
	return u.String()
}

type subDoc struct {
	IMSI     string   `bson:"imsi"`
	MSISDN   []string `bson:"msisdn"`
	Security struct {
		K   string `bson:"k"`
		OPc string `bson:"opc"`
		OP  string `bson:"op"`
		AMF string `bson:"amf"`
	} `bson:"security"`
	Slice []struct {
		Session []struct {
			Name string `bson:"name"`
		} `bson:"session"`
	} `bson:"slice"`
}

func connect(ctx context.Context, uri string) (*mongo.Client, string, error) {
	uri = strings.TrimSpace(uri)
	if !strings.HasPrefix(uri, "mongodb://") && !strings.HasPrefix(uri, "mongodb+srv://") {
		return nil, "", fmt.Errorf("%w: it must start with mongodb:// or mongodb+srv://", ErrURI)
	}
	u, err := url.Parse(uri)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %s", ErrURI, RedactURI(uri))
	}
	db := strings.TrimPrefix(u.Path, "/")
	if db == "" {
		db = "open5gs"
	}
	opts := options.Client().ApplyURI(uri).SetServerSelectionTimeout(8 * time.Second).SetConnectTimeout(8 * time.Second).
		SetReadPreference(readpref.PrimaryPreferred()).SetAppName("easyims-import")
	c, err := mongo.Connect(opts)
	if err != nil {
		return nil, "", fmt.Errorf("connect to %s: %w", RedactURI(uri), err)
	}
	if err := c.Ping(ctx, readpref.PrimaryPreferred()); err != nil {
		_ = c.Disconnect(context.WithoutCancel(ctx))
		return nil, "", fmt.Errorf("connect to %s: %w", RedactURI(uri), err)
	}
	return c, db, nil
}

func (d subDoc) candidate() Candidate {
	c := Candidate{IMSI: d.IMSI, MSISDNs: []string{}}
	for _, m := range d.MSISDN {
		if m = strings.TrimSpace(m); m != "" {
			c.MSISDNs = append(c.MSISDNs, m)
		}
	}
	for _, s := range d.Slice {
		for _, ss := range s.Session {
			if strings.EqualFold(ss.Name, "ims") {
				c.IMS = true
			}
		}
	}
	switch {
	case d.Security.OPc != "":
		c.KeyType = "opc"
	case d.Security.OP != "":
		c.KeyType = "op"
	}
	switch {
	case len(c.IMSI) != 15:
		c.Problem = "IMSI is not 15 digits"
	case d.Security.K == "" || c.KeyType == "":
		c.Problem = "no K/OPc in Open5GS"
	case len(c.MSISDNs) == 0:
		c.Problem = "no MSISDN: IMS needs a phone number"
	case !c.IMS:
		c.Problem = "no ims APN/DNN in Open5GS, so it can't reach the IMS"
	}
	return c
}

// ScanSubscribers lists Open5GS subscribers and marks those already in the HSS.
func ScanSubscribers(ctx context.Context, uri string, hss HSS) (*Scan, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	c, db, err := connect(ctx, uri)
	if err != nil {
		return nil, err
	}
	defer func() { _ = c.Disconnect(context.WithoutCancel(ctx)) }()
	cur, err := c.Database(db).Collection("subscribers").Find(ctx, bson.D{},
		options.Find().SetProjection(bson.D{{Key: "imsi", Value: 1}, {Key: "msisdn", Value: 1}, {Key: "security", Value: 1}, {Key: "slice.session.name", Value: 1}}).SetLimit(maxSubscribers))
	if err != nil {
		return nil, fmt.Errorf("read subscribers: %w", err)
	}
	defer cur.Close(ctx)
	var cands []Candidate
	for cur.Next(ctx) {
		var d subDoc
		if err := cur.Decode(&d); err != nil {
			continue
		}
		cands = append(cands, d.candidate())
		d.Security.K, d.Security.OPc, d.Security.OP = "", "", ""
	}
	if err := cur.Err(); err != nil {
		return nil, err
	}
	return markInHSS(ctx, db, cands, hss)
}

// maxSubscribers bounds what one scan or dump reads.
const maxSubscribers = 100000

// markInHSS builds the scan of the candidates (from MongoDB or a dump),
// marking the subscribers already in the HSS. Candidates never carry keys.
func markInHSS(ctx context.Context, db string, cands []Candidate, hss HSS) (*Scan, error) {
	out := &Scan{Database: db, Candidates: []Candidate{}}
	for _, cand := range cands {
		if _, err := hss.Get(ctx, cand.IMSI); err == nil {
			cand.InHSS = true
		} else if !errors.Is(err, subscribers.ErrNotFound) {
			return nil, err
		}
		out.Candidates = append(out.Candidates, cand)
	}
	sort.Slice(out.Candidates, func(i, j int) bool { return out.Candidates[i].IMSI < out.Candidates[j].IMSI })
	return out, nil
}

// Result is one subscriber's import outcome.
type Result struct {
	IMSI   string `json:"imsi"`
	Status string `json:"status" enum:"created,skipped,failed"`
	Detail string `json:"detail,omitempty"`
}

// errNotInSource reports an IMSI the source doesn't have.
var errNotInSource = errors.New("not in Open5GS")

// Import creates the chosen Open5GS subscribers in the HSS. Keys are read
// from MongoDB and handed straight to the HSS.
func Import(ctx context.Context, uri string, imsis []string, hss HSS) ([]Result, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	c, db, err := connect(ctx, uri)
	if err != nil {
		return nil, err
	}
	defer func() { _ = c.Disconnect(context.WithoutCancel(ctx)) }()
	coll := c.Database(db).Collection("subscribers")
	return importDocs(ctx, imsis, func(imsi string) (subDoc, error) {
		var d subDoc
		err := coll.FindOne(ctx, bson.D{{Key: "imsi", Value: imsi}}).Decode(&d)
		if errors.Is(err, mongo.ErrNoDocuments) {
			return d, errNotInSource
		}
		return d, err
	}, hss), nil
}

// importDocs creates the chosen subscribers in the HSS, reading each one's
// document (with its keys) from lookup. Keys go from the document straight
// to the HSS and are dropped right after.
func importDocs(ctx context.Context, imsis []string, lookup func(imsi string) (subDoc, error), hss HSS) []Result {
	out := make([]Result, 0, len(imsis))
	for _, imsi := range imsis {
		d, err := lookup(imsi)
		if errors.Is(err, errNotInSource) {
			out = append(out, Result{IMSI: imsi, Status: "failed", Detail: "not in Open5GS"})
			continue
		}
		if err != nil {
			out = append(out, Result{IMSI: imsi, Status: "failed", Detail: err.Error()})
			continue
		}
		cand := d.candidate()
		if cand.Problem != "" {
			out = append(out, Result{IMSI: imsi, Status: "skipped", Detail: cand.Problem})
			continue
		}
		in := subscribers.Input{IMSI: d.IMSI, MSISDN: cand.MSISDNs[0], ExtraMSISDNs: cand.MSISDNs[1:],
			Keys: subscribers.Keys{Ki: d.Security.K, OPc: d.Security.OPc, OP: d.Security.OP, AMF: d.Security.AMF}}
		if in.OPc != "" {
			in.OP = ""
		}
		_, err = hss.Create(ctx, in)
		in.Ki, in.OPc, in.OP = "", "", ""
		d.Security.K, d.Security.OPc, d.Security.OP = "", "", ""
		switch {
		case errors.Is(err, subscribers.ErrExists):
			out = append(out, Result{IMSI: imsi, Status: "skipped", Detail: err.Error()})
		case err != nil:
			out = append(out, Result{IMSI: imsi, Status: "failed", Detail: err.Error()})
		default:
			out = append(out, Result{IMSI: imsi, Status: "created"})
		}
	}
	return out
}
