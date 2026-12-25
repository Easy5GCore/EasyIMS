package configengine

import (
	"github.com/Easy5GCore/EasyCore-HA/hadb"

	_ "github.com/paulmataruso/easyims/internal/haprod" // the HA module's EasyIMS names
)

// haOwned reports whether a file inside a component's directory belongs to
// the high-availability module, not to the component: MariaDB's replication
// drop-in differs on each node of a pair (its server_id) and is rewritten by
// the pairing, so it is neither shown, recorded nor restored here.
func haOwned(path string) bool {
	return path == hadb.MariaDBDropInPath
}
