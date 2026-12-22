package haprod

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/Easy5GCore/EasyCore-HA/hadb"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
)

func TestEasyIMSNames(t *testing.T) {
	for got, want := range map[string]string{
		hanode.Path:            "/etc/easyims/node.yaml",
		hanode.ActiveMarker:    "/run/easyims/ha/active",
		hanode.ActiveTarget:    "easyims-ha-active.target",
		hanode.RenderUnit:      "easyims-ha-render.service",
		ha.StatusFile:          "/run/easyims/ha/status.json",
		ha.StateFile:           "/var/lib/easyims/ha/state.json",
		ha.PairKeyFile:         "/etc/easyims/ha/pair.key",
		hactl.ControlSocket:    "/run/easyims/ha/control.sock",
		hadb.AppDatabase:       "easyims",
		hadb.SecretDir:         "/etc/easyims/ha",
		hadb.MariaDBDropInPath: "/etc/mysql/mariadb.conf.d/70-easyims-ha.cnf",
	} {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if p := hanode.Current(); p.Mongo || !p.CopyAccounts || p.RestartCounters {
		t.Errorf("product %+v", p)
	}
}

// Every package that imports the HA module must import haprod too, so the
// module's names are EasyIMS's before the package's own variables are
// initialised (Go initialises a package's imports first).
func TestEveryModuleUserImportsHaprod(t *testing.T) {
	root := filepath.Join("..", "..")
	pkgs := map[string]struct{ module, haprod bool }{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "node_modules" || d.Name() == "web" || d.Name() == ".git" || d.Name() == "test") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		dir := filepath.Dir(p)
		st := pkgs[dir]
		for _, im := range f.Imports {
			path, _ := strconv.Unquote(im.Path.Value)
			if strings.HasPrefix(path, "github.com/Easy5GCore/EasyCore-HA/") {
				st.module = true
			}
			if path == "github.com/paulmataruso/easyims/internal/haprod" {
				st.haprod = true
			}
		}
		pkgs[dir] = st
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for dir, st := range pkgs {
		if st.module && !st.haprod && !strings.HasSuffix(dir, filepath.Join("internal", "haprod")) {
			t.Errorf("%s imports the HA module but not internal/haprod", dir)
		}
	}
	_ = os.Getenv
}
