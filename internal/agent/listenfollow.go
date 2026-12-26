package agent

import (
	"fmt"
	"net"
	"net/netip"
	"os"
	"syscall"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/listenfollow"
)

// The files of the API's listen address: the configuration (read at the next
// start) and the state the running API follows.
var (
	listenConfPath = "/etc/easyims/easyims.yaml"
	listenStateDir = "/var/lib/easyims"
)

func checkListenFollow(lf *agentapi.ListenFollow) error {
	for _, a := range []string{lf.From, lf.To} {
		host, port, err := net.SplitHostPort(a)
		if err != nil {
			return fmt.Errorf("listen follow: %q is not host:port", a)
		}
		if ip, err := netip.ParseAddr(host); err != nil || ip.IsUnspecified() || ip.IsMulticast() {
			return fmt.Errorf("listen follow: %q is not a single address", a)
		}
		if port == "" {
			return fmt.Errorf("listen follow: %q has no port", a)
		}
	}
	b, err := os.ReadFile(listenConfPath)
	if err != nil {
		return err
	}
	if cur := listenfollow.ListenOf(string(b)); cur != lf.From {
		return fmt.Errorf("listen follow: the API is configured to listen on %s, not %s", cur, lf.From)
	}
	return nil
}

// followListen writes the new address into the configuration and tells the
// running API to listen on both until the confirm.
func followListen(tx string, lf *agentapi.ListenFollow) error {
	b, err := os.ReadFile(listenConfPath)
	if err != nil {
		return err
	}
	out, err := listenfollow.SetListen(string(b), lf.To)
	if err != nil {
		return err
	}
	if err := writeConfKeepingOwner(listenConfPath, []byte(out)); err != nil {
		return err
	}
	return listenfollow.Write(listenStateDir, listenfollow.State{Addresses: []string{lf.From, lf.To}, Tx: tx})
}

// restoreListen puts the configuration and the listener state back.
func restoreListen(tx string, snap txSnapshot) error {
	if err := writeConfKeepingOwner(listenConfPath, []byte(snap.ListenConf)); err != nil {
		return err
	}
	return listenfollow.Write(listenStateDir, listenfollow.State{Addresses: []string{snap.Listen.From}, Tx: tx})
}

// commitListen keeps the new address: the API listens on it alone.
func commitListen(tx string, lf *agentapi.ListenFollow) error {
	return listenfollow.Write(listenStateDir, listenfollow.State{Addresses: []string{lf.To}, Tx: tx})
}

// writeConfKeepingOwner replaces the file with the same mode and owner.
func writeConfKeepingOwner(path string, b []byte) error {
	mode, uid, gid := os.FileMode(0o640), -1, -1
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			uid, gid = int(st.Uid), int(st.Gid)
		}
	}
	if err := atomicWrite(path, b, mode); err != nil {
		return err
	}
	if uid >= 0 {
		return os.Chown(path, uid, gid)
	}
	return nil
}
