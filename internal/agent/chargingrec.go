package agent

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"syscall"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// Charging-record spools. A producer (the S-CSCF, the SMSC,
// easyims-chfgw) opens its spool for appending, writes one line and closes
// it again. The agent moves the spool aside to <spool>.taken; after a
// short wait no write into it is in flight, and the producer's next record
// starts a new spool. The API reads the taken file page by page, stores
// the records, then acknowledges, and the taken file is removed. Until
// then it is handed over again from the start (the API stores records
// idempotently).

// spoolSettle is the wait after moving a spool aside.
var spoolSettle = 200 * time.Millisecond

// spoolPage bounds one page.
const spoolPage = 1 << 20

func (s *Server) handleChargingRecords(w http.ResponseWriter, r *http.Request) {
	var req agentapi.ChargingRecordsRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	path, ok := agentapi.ChargingSpools[req.Source]
	if !ok || req.Offset < 0 {
		writeErr(w, http.StatusUnprocessableEntity, "bad_request", fmt.Errorf("unknown spool %q", req.Source))
		return
	}
	res, err := takeSpool(path, req.Offset, req.Ack)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "spool", err)
		return
	}
	writeJSON(w, res)
}

// takeSpool serves one request on a spool.
func takeSpool(path string, offset int64, ack bool) (*agentapi.ChargingRecordsResponse, error) {
	taken := path + ".taken"
	empty := &agentapi.ChargingRecordsResponse{EOF: true}
	if ack {
		if err := os.Remove(taken); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		return empty, nil
	}
	if offset == 0 {
		if _, err := os.Lstat(taken); errors.Is(err, os.ErrNotExist) {
			if err := os.Rename(path, taken); errors.Is(err, os.ErrNotExist) {
				return empty, nil
			} else if err != nil {
				return nil, err
			}
			time.Sleep(spoolSettle)
		}
	}
	// The directory belongs to the producer's (unprivileged) user: never
	// follow a link, and read only a plain file with one name.
	f, err := os.OpenFile(taken, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		_ = os.Remove(taken)
		return nil, fmt.Errorf("spool %s not read: %w", path, err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !fi.Mode().IsRegular() || (ok && st.Nlink != 1) {
		_ = os.Remove(taken)
		return nil, fmt.Errorf("spool %s is not a plain file; removed", path)
	}
	if offset >= fi.Size() {
		return &agentapi.ChargingRecordsResponse{Next: offset, EOF: true}, nil
	}
	buf := make([]byte, spoolPage)
	n, err := f.ReadAt(buf, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	buf = buf[:n]
	eof := offset+int64(n) >= fi.Size()
	if !eof {
		// Whole lines only; the rest comes with the next page.
		for i := len(buf) - 1; i >= 0; i-- {
			if buf[i] == '\n' {
				buf = buf[:i+1]
				break
			}
		}
	}
	return &agentapi.ChargingRecordsResponse{Data: string(buf), Next: offset + int64(len(buf)), EOF: eof}, nil
}
