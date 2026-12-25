// Package haprod names EasyIMS to the shared HA module
// (github.com/Easy5GCore/EasyCore-HA): its directories (/etc/easyims,
// /var/lib/easyims, /run/easyims), units (easyims-ha-*), MariaDB databases
// and texts. Every package that uses the module imports it, so the names are
// set before anything reads them (a test enforces the import).
package haprod

import "github.com/Easy5GCore/EasyCore-HA/hanode"

// Databases are the MariaDB databases of an EasyIMS node: the app database
// first, then the IMS components' (a re-seed and an archive dump those that
// exist; the binary log replicates the whole server).
var Databases = []string{"easyims", "pcscf", "icscf", "scscf", "ims_hss_db", "mmtel", "mms"}

// Product is EasyIMS as the HA module sees it: MariaDB only (no MongoDB),
// the components' accounts copied at a re-seed (the deploy creates them
// before a pair's binary log exists), no GTP-C restart counters.
var Product = hanode.Product{
	Name:         "easyims",
	Display:      "EasyIMS",
	Databases:    Databases,
	CopyAccounts: true,
}

func init() {
	if err := hanode.Configure(Product); err != nil {
		panic("EasyIMS HA product: " + err.Error())
	}
}
