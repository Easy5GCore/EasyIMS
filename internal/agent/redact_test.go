package agent

import (
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/logging"
)

const (
	testK   = "465B5CE8B199B49FAA5F0A2EE238A6BC"
	testOPc = "E8ED289DEBA952E4283B54E88E6183CA"
)

func TestRedactLogLine(t *testing.T) {
	cases := []struct {
		name   string
		in     string
		secret []string // must not survive
		keep   []string // must survive
	}{
		{"pyhss input K", "Input K:  " + testK, []string{testK}, []string{"Input K:"}},
		{"pyhss OPc bytes", `Input OPc:  b'\xe8\xed( \x9d\xeb\xa9R'`, []string{`\x9d`, `\xe8`}, []string{"Input OPc:"}},
		{"pyhss RAND is", "RAND is: b'0123456789abcdef'", []string{"0123456789abcdef"}, []string{"RAND is:"}},
		{"pyhss generated", "Generated KASME: b\"\\x01\\x02'x\"", []string{`\x01`}, []string{"Generated KASME:"}},
		{"pyhss output xres", "output xres: 0a1b2c3d4e5f6071", []string{"0a1b2c3d4e5f6071"}, nil},
		{"pyhss auc dict",
			"Got back result: {'auc_id': 1, 'ki': '" + testK + "', 'opc': '" + testOPc + "', 'amf': '8000', 'sqn': 1312, 'imsi': '001010000000001', 'pin1': '1234', 'adm1': '87654321', 'psk': None}",
			[]string{testK, testOPc, "1312", "'1234'", "87654321"},
			[]string{"'imsi': '001010000000001'", "'amf': '8000'", "'auc_id': 1"}},
		{"json", `{"ki":"` + testK + `","opc": "` + testOPc + `","imsi":"001010000000001"}`, []string{testK, testOPc}, []string{"001010000000001"}},
		{"kamailio digest", `uri=sip:ims.mnc001.mcc001.3gppnetwork.org nonce=QUJDREVGR0g+/= response=0123abcd qop=auth nc=00000001 cnonce=deadbeef hbody=x`,
			[]string{"QUJDREVGR0g+/=", "0123abcd", "deadbeef"}, []string{"uri=sip:ims.mnc001.mcc001.3gppnetwork.org", "qop=auth", "nc=00000001"}},
		{"authorization header", `Authorization: Digest username="001010000000001@ims.mnc001.mcc001.3gppnetwork.org",realm="ims.mnc001.mcc001.3gppnetwork.org",nonce="AbCdEf==",uri="sip:ims",response="99887766",algorithm=AKAv1-MD5`,
			[]string{"AbCdEf==", "99887766"}, []string{`username="001010000000001@ims.mnc001.mcc001.3gppnetwork.org"`, "algorithm=AKAv1-MD5"}},
		{"www-authenticate ck ik", `WWW-Authenticate: Digest realm="ims", nonce="Zm9vYmFy", algorithm=AKAv1-MD5, ck="00112233445566778899aabbccddeeff", ik="ffeeddccbbaa99887766554433221100"`,
			[]string{"Zm9vYmFy", "00112233445566778899aabbccddeeff", "ffeeddccbbaa99887766554433221100"}, []string{"algorithm=AKAv1-MD5"}},
		{"ims_auth UE said", "UE said: 0a1b2c and we expect 3d4e5f ha1 a1b2c3d4 (REGISTER)", []string{"0a1b2c", "3d4e5f", "a1b2c3d4"}, []string{"(REGISTER)"}},
		{"ims_auth mismatch", "UE said: 0a1b2c, but we expect 3d4e5f : authenticate(b64) is [Zm9vYmFy], authenticate(hex) is [666f6f], authorise is [16] [qwerty]",
			[]string{"0a1b2c", "3d4e5f", "Zm9vYmFy", "666f6f", "qwerty"}, nil},
		{"ims_auth new vector", "ims_auth [authorize.c:1557]: new_auth_vector(): new auth-vector with ck [0011aabb] with status 0",
			[]string{"0011aabb"}, []string{"with status 0"}},
		{"ims_auth auts", "IMS Auth Synchronization requested <QXV0c1ZhbHVl>", []string{"QXV0c1ZhbHVl"}, []string{"Synchronization requested"}},
		{"db url", "connecting to mysql+pymysql://pyhss:S3cretPw@127.0.0.1/hss failed", []string{"S3cretPw"}, []string{"pyhss:", "@127.0.0.1/hss"}},
		{"redis url", "redis://:hunter2@localhost:6379/0", []string{"hunter2"}, []string{"localhost:6379"}},
		{"provisioning key", "Provisioning-Key: abc123XYZ", []string{"abc123XYZ"}, nil},
		{"prefixed password", "db_password=letmein redis.secret=s3", []string{"letmein", "=s3"}, nil},
		{"bearer", "Authorization: Bearer eyJhbGciOi.payload.sig", []string{"eyJhbGciOi"}, nil},
		{"pem", "key:\n-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAA\n-----END OPENSSH PRIVATE KEY-----\ndone",
			[]string{"b3BlbnNzaC1rZXktdjEAAAAA"}, []string{"done"}},
		{"long hex", "AVP 0x" + testK + " and " + strings.ToLower(testOPc) + "01", []string{testK, strings.ToLower(testOPc)}, []string{"AVP"}},
		{"call-id kept", "Call-ID: " + strings.ToLower(testK) + " from 10.0.0.1", nil, []string{strings.ToLower(testK), "10.0.0.1"}},
		{"benign", "REGISTER sip:ims.mnc001.mcc001.3gppnetwork.org from 10.45.0.2:5060 imsi 001010000000001 call-id 1-2345@10.0.0.1",
			nil, []string{"REGISTER sip:ims.mnc001.mcc001.3gppnetwork.org from 10.45.0.2:5060 imsi 001010000000001 call-id 1-2345@10.0.0.1"}},
		{"benign randomly", "Randomly picked SCSCF address sip:scscf from pool", nil, []string{"Randomly picked SCSCF address sip:scscf from pool"}},
		{"short hex kept", "branch=z9hG4bK1234abcd tag=deadbeef", nil, []string{"z9hG4bK1234abcd", "tag=deadbeef"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := RedactLogLine(c.in)
			for _, s := range c.secret {
				if strings.Contains(got, s) {
					t.Errorf("secret %q survived: %q", s, got)
				}
			}
			for _, s := range c.keep {
				if !strings.Contains(got, s) {
					t.Errorf("lost %q: %q", s, got)
				}
			}
			if c.secret != nil && !strings.Contains(got, logging.Redacted) {
				t.Errorf("no redaction marker: %q", got)
			}
			if again := RedactLogLine(got); again != got {
				t.Errorf("not idempotent:\n%q\n%q", got, again)
			}
		})
	}
}

func BenchmarkRedactLogLine(b *testing.B) {
	line := `INFO: <script>: REGISTER from sip:001010000000001@ims.mnc001.mcc001.3gppnetwork.org (10.45.0.2:5060) to sip:ims.mnc001.mcc001.3gppnetwork.org, Call-ID 1-2345@10.0.0.1`
	for b.Loop() {
		_ = RedactLogLine(line)
	}
}
