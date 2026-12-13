package agent

import (
	"bytes"
	"context"
	"debug/elf"
	"encoding/binary"
	"io"
	"os/exec"
	"os/user"
	"strconv"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// Why a process dumped core: the kernel's own NT_SIGINFO note in the core
// file holds the siginfo of the signal that killed it. A positive si_code
// means the kernel raised it (a fault: SEGV_MAPERR, BUS_ADRERR, ...);
// SI_USER (kill), SI_QUEUE (sigqueue) and SI_TKILL (tgkill) mean a process
// sent it, and si_pid/si_uid name the sender. The sender's name is not
// recorded anywhere (it has usually exited by the time anyone looks), so
// only its PID and user are shown.

const (
	siUser  = 0
	siQueue = -1
	siTKill = -6
	// ntSIGINFO is the core note type of the siginfo ("SIGI").
	ntSIGINFO = 0x53494749
	// corePrefix is how much of a core is read: the notes follow the
	// program headers at the start of the file.
	corePrefix = 8 << 20
	// causeLookups bounds the cores read in one request; the rest are read
	// by later requests (the results are cached).
	causeLookups = 4
)

type crashCause struct {
	cause     string
	senderPID int
	senderUID int
}

// causeCache keeps each core file's cause: a core file never changes.
type causeCache struct {
	mu sync.Mutex
	m  map[string]crashCause
}

var causes = &causeCache{m: map[string]crashCause{}}

// addCauses fills in why each crash happened, from its core file when it
// was kept. files[i] is items[i]'s core file ("" when not kept).
func addCauses(ctx context.Context, items []agentapi.Crash, files []string, read func(context.Context, string) ([]byte, error)) {
	looked := 0
	for i := len(items) - 1; i >= 0; i-- {
		f := files[i]
		if f == "" {
			continue
		}
		causes.mu.Lock()
		c, ok := causes.m[f]
		causes.mu.Unlock()
		if !ok {
			if looked >= causeLookups {
				continue
			}
			looked++
			b, err := read(ctx, f)
			if err != nil && len(b) == 0 {
				continue
			}
			c = causeFromCore(b, items[i].PID)
			causes.mu.Lock()
			causes.m[f] = c
			causes.mu.Unlock()
		}
		setCause(&items[i], c)
	}
}

func setCause(c *agentapi.Crash, k crashCause) {
	c.Cause = k.cause
	if k.cause == agentapi.CrashSignal {
		c.SenderPID = k.senderPID
		c.SenderUser = strconv.Itoa(k.senderUID)
		if u, err := user.LookupId(c.SenderUser); err == nil {
			c.SenderUser = u.Username
		}
	}
}

// readCorePrefix reads the start of a kept core file (systemd-coredump
// decompresses it).
func readCorePrefix(ctx context.Context, file string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "coredumpctl", "dump", "--no-pager", "-q", "COREDUMP_FILENAME="+file)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	b, rerr := io.ReadAll(io.LimitReader(out, corePrefix))
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	return b, rerr
}

// causeFromCore reads the NT_SIGINFO note of a core file's start. pid is
// the crashed process: a signal it sent itself (abort, raise) is "self".
func causeFromCore(core []byte, pid int) crashCause {
	f, err := elf.NewFile(bytes.NewReader(core))
	if err != nil || f.Type != elf.ET_CORE {
		return crashCause{}
	}
	// The siginfo union starts after si_signo, si_errno and si_code, at
	// the union's alignment: 16 on 64-bit, 12 on 32-bit. For kill, sigqueue
	// and tgkill it starts with si_pid, si_uid.
	union := 12
	if f.Class == elf.ELFCLASS64 {
		union = 16
	}
	for _, p := range f.Progs {
		if p.Type != elf.PT_NOTE || p.Filesz == 0 || p.Filesz > 1<<20 {
			continue
		}
		data := make([]byte, p.Filesz)
		if _, err := p.ReadAt(data, 0); err != nil {
			return crashCause{}
		}
		desc, ok := findNote(data, f.ByteOrder, ntSIGINFO)
		if !ok || len(desc) < union+8 {
			continue
		}
		code := int32(f.ByteOrder.Uint32(desc[8:]))
		switch {
		case code > 0:
			return crashCause{cause: agentapi.CrashFault}
		case code == siUser || code == siQueue || code == siTKill:
			from := int(int32(f.ByteOrder.Uint32(desc[union:])))
			if from == pid {
				return crashCause{cause: agentapi.CrashSelf}
			}
			return crashCause{cause: agentapi.CrashSignal, senderPID: from, senderUID: int(f.ByteOrder.Uint32(desc[union+4:]))}
		}
		return crashCause{}
	}
	return crashCause{}
}

// findNote returns the descriptor of the first note of type typ named
// CORE.
func findNote(b []byte, bo binary.ByteOrder, typ uint32) ([]byte, bool) {
	align := func(n uint32) int { return int((n + 3) &^ 3) }
	for len(b) >= 12 {
		namesz, descsz, t := bo.Uint32(b), bo.Uint32(b[4:]), bo.Uint32(b[8:])
		b = b[12:]
		if namesz > 1<<16 || descsz > 1<<20 || align(namesz)+int(descsz) > len(b) {
			return nil, false
		}
		name := b[:namesz]
		b = b[align(namesz):]
		desc := b[:descsz]
		b = b[min(align(descsz), len(b)):]
		if t == typ && string(bytes.TrimRight(name, "\x00")) == "CORE" {
			return desc, true
		}
	}
	return nil, false
}
