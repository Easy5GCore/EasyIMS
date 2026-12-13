package agent

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"testing"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// fakeCore is the start of a 64-bit little-endian core file: the ELF
// header, one PT_NOTE program header and its notes (a prstatus note, then
// the siginfo of the fatal signal).
func fakeCore(code, from int32, uid uint32) []byte {
	le := binary.LittleEndian
	note := func(b *bytes.Buffer, typ uint32, desc []byte) {
		_ = binary.Write(b, le, []uint32{5, uint32(len(desc)), typ})
		b.WriteString("CORE\x00\x00\x00\x00")
		b.Write(desc)
		for b.Len()%4 != 0 {
			b.WriteByte(0)
		}
	}
	var notes bytes.Buffer
	note(&notes, 1, make([]byte, 336))
	si := make([]byte, 128)
	le.PutUint32(si[0:], 11) // SIGSEGV
	le.PutUint32(si[8:], uint32(code))
	le.PutUint32(si[16:], uint32(from))
	le.PutUint32(si[20:], uid)
	note(&notes, ntSIGINFO, si)

	var b bytes.Buffer
	b.Write([]byte{0x7f, 'E', 'L', 'F', 2, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	_ = binary.Write(&b, le, struct {
		Type, Machine              uint16
		Version                    uint32
		Entry, Phoff, Shoff        uint64
		Flags                      uint32
		Ehsize, Phentsize, Phnum   uint16
		Shentsize, Shnum, Shstrndx uint16
	}{Type: 4, Machine: 62, Version: 1, Phoff: 64, Ehsize: 64, Phentsize: 56, Phnum: 1, Shentsize: 64})
	_ = binary.Write(&b, le, struct {
		Type, Flags                          uint32
		Off, Vaddr, Paddr, Filesz, Memsz, Al uint64
	}{Type: 4, Off: 120, Filesz: uint64(notes.Len()), Al: 1})
	b.Write(notes.Bytes())
	return b.Bytes()
}

func TestCauseFromCore(t *testing.T) {
	// SEGV_MAPERR: the kernel raised it.
	if c := causeFromCore(fakeCore(1, 0, 0), 4242); c.cause != agentapi.CrashFault {
		t.Fatalf("fault: %+v", c)
	}
	// kill -SEGV from PID 651959 as root (SI_USER).
	if c := causeFromCore(fakeCore(0, 651959, 0), 4242); c.cause != agentapi.CrashSignal || c.senderPID != 651959 || c.senderUID != 0 {
		t.Fatalf("kill: %+v", c)
	}
	// abort(): tgkill from the process itself (SI_TKILL).
	if c := causeFromCore(fakeCore(-6, 4242, 104), 4242); c.cause != agentapi.CrashSelf {
		t.Fatalf("abort: %+v", c)
	}
	// Not a core, cut short, or an si_code that names no sender: unknown.
	for name, b := range map[string][]byte{"empty": nil, "junk": []byte("not an ELF file"), "short": fakeCore(1, 0, 0)[:130], "timer": fakeCore(-2, 0, 0)} {
		if c := causeFromCore(b, 4242); c.cause != "" {
			t.Errorf("%s: %+v", name, c)
		}
	}
}

func TestAddCauses(t *testing.T) {
	causes.m = map[string]crashCause{}
	items := []agentapi.Crash{{Unit: "a.service", PID: 10}, {Unit: "b.service", PID: 11}, {Unit: "c.service", PID: 12}}
	files := []string{"/core.a", "", "/core.c"}
	reads := 0
	read := func(_ context.Context, f string) ([]byte, error) {
		reads++
		switch f {
		case "/core.a":
			return fakeCore(0, 99, 0), nil
		}
		return nil, errors.New("gone")
	}
	addCauses(context.Background(), items, files, read)
	if items[0].Cause != agentapi.CrashSignal || items[0].SenderPID != 99 || items[0].SenderUser != "root" {
		t.Fatalf("a: %+v", items[0])
	}
	if items[1].Cause != "" || items[2].Cause != "" {
		t.Fatalf("b, c: %+v %+v", items[1], items[2])
	}
	// The kept core is read once; a failed read is tried again.
	addCauses(context.Background(), items, files, read)
	if reads != 3 {
		t.Fatalf("reads %d", reads)
	}
}
