// Command catalog-gen builds the settings catalog (internal/catalog/data)
// from the upstream sources of the component versions EasyIMS ships:
//
//   - Kamailio 6.0.5: every module parameter from the docbook module docs of
//     the release tarball, and the core parameters from the kamailio-wiki core
//     cookbook for 6.0.x;
//   - pyHSS 2.0.2: every key of its upstream config.yaml (comments are the
//     docs), plus keys its code reads that the default config omits;
//   - rtpengine mr13.5.1.4: every daemon option from docs/rtpengine.md,
//     cross-checked against the option tables in the daemon source;
//   - Redis 8.0.5: every directive of the config table in src/config.c,
//     documented by the upstream redis.conf, plus CONFIG GET * of the
//     installed server for defaults the source leaves to macros. Also writes
//     the directive list the redis.conf parser uses
//     (internal/cfgformat/redis_directives.txt);
//   - MariaDB 11.8.6: every server and client option from the --verbose
//     --help output of the installed mariadbd and mariadb.
//
// The Redis and MariaDB inputs that only an installed server can give are
// captured on an appliance into the -local directory:
//
//	redis-config-get.json      CONFIG GET * as a JSON object name -> value
//	                           (blank the values of requirepass/masterauth)
//	redis.conf                 the installed /etc/redis/redis.conf (optional)
//	mariadbd-help.txt          mariadbd --no-defaults --verbose --help
//	mariadb-client-help.txt    mariadb --no-defaults --verbose --help
//
// Without -local those two catalogs are left as they are. -only builds a
// subset (e.g. -only redis,mariadb).
//
// Downloads are cached in -cache (never commit them). Output is
// deterministic, so re-running with the same pins produces identical files.
//
//	go run ./cmd/catalog-gen -cache /path/to/cache -local /path/to/captures -out internal/catalog/data
package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/catalog"
)

// Pinned upstream versions. Update these (and re-run) when EasyIMS moves to
// a new release of a component.
const (
	kamailioVersion = "6.0.5"
	// kamailio-wiki has no release tags; pin the commit of its main branch.
	kamailioWikiCommit = "67707b2cb01ddedde954bd70c1445be763bfaa0a"
	pyhssVersion       = "2.0.2"
	rtpengineTag       = "mr13.5.1.4"
)

var (
	kamailioTarball = "https://github.com/kamailio/kamailio/archive/refs/tags/" + kamailioVersion + ".tar.gz"
	kamailioCoreMD  = "https://raw.githubusercontent.com/kamailio/kamailio-wiki/" + kamailioWikiCommit + "/docs/cookbooks/6.0.x/core.md"
	// kamailioSourceURL links module sources at the pinned tag.
	kamailioSourceURL = "https://github.com/kamailio/kamailio/blob/" + kamailioVersion + "/src/modules/"
	pyhssTarball      = "https://github.com/pyhss/pyhss/archive/refs/tags/" + pyhssVersion + ".tar.gz"
	rtpengineRaw      = "https://raw.githubusercontent.com/sipwise/rtpengine/" + rtpengineTag + "/"
)

func main() {
	cache := flag.String("cache", filepath.Join(os.TempDir(), "easyims-catalog-cache"), "download cache directory")
	out := flag.String("out", "internal/catalog/data", "output directory")
	local := flag.String("local", "", "directory with the captures of an installed Redis and MariaDB (see the package doc)")
	cfgDir := flag.String("cfgformat", "internal/cfgformat", "where to write redis_directives.txt")
	only := flag.String("only", "", "comma-separated projects to build (default: all)")
	flag.Parse()
	log.SetFlags(0)
	if err := os.MkdirAll(*cache, 0o755); err != nil {
		log.Fatal(err)
	}
	f := &fetcher{dir: *cache}
	want := func(p string) bool {
		return *only == "" || slices.Contains(strings.Split(*only, ","), p)
	}
	built := map[string]*catalog.DataFile{}

	if want("kamailio") {
		kam, err := buildKamailio(f)
		if err != nil {
			log.Fatalf("kamailio: %v", err)
		}
		built["kamailio"] = kam
	}
	if want("pyhss") {
		hss, err := buildPyHSS(f)
		if err != nil {
			log.Fatalf("pyhss: %v", err)
		}
		built["pyhss"] = hss
	}
	if want("rtpengine") {
		rtp, err := buildRtpengine(f)
		if err != nil {
			log.Fatalf("rtpengine: %v", err)
		}
		built["rtpengine"] = rtp
	}
	readLocal := func(name string, required bool) string {
		b, err := os.ReadFile(filepath.Join(*local, name))
		if err != nil && required {
			log.Fatalf("%s: %v", name, err)
		}
		return string(b)
	}
	switch {
	case *local == "" && (want("redis") || want("mariadb")):
		log.Printf("redis, mariadb: no -local captures; keeping the committed catalogs")
	default:
		if want("redis") {
			get := readLocal("redis-config-get.json", true)
			rd, names, err := buildRedis(f, []byte(get), readLocal("redis.conf", false))
			if err != nil {
				log.Fatalf("redis: %v", err)
			}
			built["redis"] = rd
			txt := "# Directives Redis " + redisVersion + " accepts in its config file (with aliases).\n" +
				"# Generated by cmd/catalog-gen; do not edit.\n" + strings.Join(names, "\n") + "\n"
			if err := os.WriteFile(filepath.Join(*cfgDir, "redis_directives.txt"), []byte(txt), 0o644); err != nil {
				log.Fatal(err)
			}
		}
		if want("mariadb") {
			built["mariadb"] = buildMariaDB(readLocal("mariadbd-help.txt", true), readLocal("mariadb-client-help.txt", true))
		}
	}
	for name, df := range built {
		if err := write(filepath.Join(*out, name+".json.gz"), df); err != nil {
			log.Fatal(err)
		}
		log.Printf("%s %s: %d entries", df.Project, df.Version, len(df.Entries))
	}
}

// finalize normalises fields every source shares.
func finalize(e *catalog.Entry) {
	e.Description = strings.TrimSpace(e.Description)
	if e.Type == catalog.TypeEnum && e.Default == "" && e.DefaultText != "" {
		for _, v := range e.Values {
			if strings.HasPrefix(e.DefaultText, v) && (len(e.DefaultText) == len(v) || !isWordByte(e.DefaultText[len(v)])) {
				e.Default = v
				break
			}
		}
	}
	if strings.Trim(e.DefaultText, "\"'“”‘’") == e.Default {
		e.DefaultText = ""
	}
	if e.Type != catalog.TypeInt && e.Type != catalog.TypeFloat {
		e.Unit = ""
	}
}

func isWordByte(c byte) bool {
	return c == '_' || c == '-' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func write(path string, df *catalog.DataFile) error {
	for i := range df.Entries {
		finalize(&df.Entries[i])
	}
	sort.SliceStable(df.Entries, func(i, j int) bool { return df.Entries[i].Key < df.Entries[j].Key })
	raw, err := json.Marshal(df)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	zw.ModTime = time.Time{} // deterministic output
	if _, err := zw.Write(raw); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}

// fetcher downloads URLs once into a cache directory.
type fetcher struct{ dir string }

func (f *fetcher) get(url string) ([]byte, error) {
	h := sha256.Sum256([]byte(url))
	p := filepath.Join(f.dir, hex.EncodeToString(h[:8])+"-"+filepath.Base(url))
	if b, err := os.ReadFile(p); err == nil {
		return b, nil
	}
	log.Printf("downloading %s", url)
	c := &http.Client{Timeout: 5 * time.Minute}
	resp, err := c.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
	if err != nil {
		return nil, err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return nil, err
	}
	return b, os.Rename(tmp, p)
}

// --- shared text helpers ---

var spaceRun = strings.NewReplacer("\t", " ", "\r", "")

// collapse normalises whitespace runs within a paragraph to single spaces.
func collapse(s string) string {
	return strings.Join(strings.Fields(spaceRun.Replace(s)), " ")
}

func secretName(name string) bool {
	n := strings.ToLower(name)
	for _, w := range []string{"password", "passwd", "secret", "api_key", "apikey", "token", "requirepass", "provisioning_key"} {
		if strings.Contains(n, w) {
			return true
		}
	}
	return strings.HasSuffix(n, "-pass") || strings.HasSuffix(n, "_pass")
}
