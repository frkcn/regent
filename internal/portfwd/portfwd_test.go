package portfwd

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"strings"
	"testing"

	"github.com/frkcn/regent/internal/run"
)

// procSample is a fresh Linux environment's /proc/net/tcp and tcp6, plus a server on
// 0.0.0.0:3000, one on ::1:5173 (Vite's default), one on 127.0.0.1:8000, an established
// connection and one on ::ffff:127.0.0.1:9000.
const procSample = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000:0016 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 1067 1 0 100 0 0 10 0
   1: 0440A8C0:0016 0140A8C0:F975 01 00000000:00000000 02:000AFC77 00000000     0        0 1340 4 0 20 4 15 21 -1
   2: 00000000:0BB8 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 2000 1 0 100 0 0 10 0
   3: 0100007F:1F40 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 2001 1 0 100 0 0 10 0
  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000000000000000000000000000:0016 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 1068 1 0 100 0 0 10 0
   1: 00000000000000000000000001000000:1435 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 2002 1 0 100 0 0 10 0
   2: 0000000000000000FFFF00000100007F:2328 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 2003 1 0 100 0 0 10 0
`

func TestParseProcNet(t *testing.T) {
	got := ParseProcNet(procSample)
	want := []Listener{
		{netip.MustParseAddr("0.0.0.0"), 22},
		{netip.MustParseAddr("0.0.0.0"), 3000},
		{netip.MustParseAddr("127.0.0.1"), 8000},
		{netip.MustParseAddr("::"), 22},
		{netip.MustParseAddr("::1"), 5173},
		{netip.MustParseAddr("127.0.0.1"), 9000},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseProcNet =\n%v\nwant\n%v", got, want)
	}
}

func TestWanted(t *testing.T) {
	ls := ParseProcNet(procSample)
	ls = append(ls,
		Listener{netip.MustParseAddr("192.168.64.4"), 4000},
		Listener{netip.MustParseAddr("::"), 3000}, // 3000 on both stacks: one forward
		Listener{netip.MustParseAddr("0.0.0.0"), 8080},
	)
	got := Wanted(ls, func(p int) bool { return p == 8080 })
	want := map[int]string{3000: "127.0.0.1", 4000: "192.168.64.4", 5173: "::1", 8000: "127.0.0.1", 9000: "127.0.0.1"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Wanted = %v, want %v", got, want)
	}
}

// fakeSession is a guest whose listeners the test sets, on a Mac where busy ports are taken.
type fakeSession struct {
	listeners []Listener
	listErr   error
	busy      map[int]bool
	open      map[int]string
	calls     []string
}

func (f *fakeSession) Listeners(context.Context) ([]Listener, error) { return f.listeners, f.listErr }

func (f *fakeSession) Forward(_ context.Context, port int, target string) error {
	f.calls = append(f.calls, fmt.Sprintf("forward %d %s", port, target))
	if f.busy[port] {
		return errors.New("mux_client_forward: forwarding request failed: Port forwarding failed")
	}
	f.open[port] = target
	return nil
}

func (f *fakeSession) Cancel(_ context.Context, port int, target string) error {
	f.calls = append(f.calls, fmt.Sprintf("cancel %d %s", port, target))
	delete(f.open, port)
	return nil
}

func listen(ports ...int) []Listener {
	var out []Listener
	for _, p := range ports {
		out = append(out, Listener{netip.MustParseAddr("0.0.0.0"), p})
	}
	return out
}

func TestForwardsFollowTheGuest(t *testing.T) {
	s := &fakeSession{busy: map[int]bool{5432: true}, open: map[int]string{}}
	var f Forwards
	var logs []string
	logf := func(format string, a ...any) { logs = append(logs, fmt.Sprintf(format, a...)) }
	ctx := context.Background()
	step := func(name string, ports []int, wantFwd, wantBusy []int) {
		t.Helper()
		s.listeners = listen(ports...)
		st, err := f.Sync(ctx, s, nil, logf)
		if err != nil {
			t.Fatal(err)
		}
		if fmt.Sprint(st.Forwarded) != fmt.Sprint(wantFwd) || fmt.Sprint(st.Busy) != fmt.Sprint(wantBusy) {
			t.Errorf("%s: forwarded %v busy %v, want %v and %v", name, st.Forwarded, st.Busy, wantFwd, wantBusy)
		}
		if len(s.open) != len(wantFwd) {
			t.Errorf("%s: %d forwards open, want %d", name, len(s.open), len(wantFwd))
		}
	}
	step("a server starts", []int{22, 3000}, []int{3000}, nil)
	step("a database on a port this Mac uses", []int{22, 3000, 5432}, []int{3000}, []int{5432})
	s.calls = nil
	step("nothing changed", []int{22, 3000, 5432}, []int{3000}, []int{5432})
	if fmt.Sprint(s.calls) != "[forward 5432 127.0.0.1]" {
		t.Errorf("an unchanged guest should only retry the busy port: %v", s.calls)
	}
	busyLogs := 0
	for _, l := range logs {
		if strings.Contains(l, "5432") {
			busyLogs++
		}
	}
	if busyLogs != 1 {
		t.Errorf("a busy port should be logged once, got %d: %q", busyLogs, logs)
	}
	delete(s.busy, 5432)
	step("this Mac frees the port", []int{22, 3000, 5432}, []int{3000, 5432}, nil)
	step("the server stops", []int{22, 5432}, []int{5432}, nil)
	if _, ok := s.open[3000]; ok {
		t.Error("the closed server's forward is still open")
	}
}

func TestForwardsKeepStateWhenListingFails(t *testing.T) {
	s := &fakeSession{open: map[int]string{}, listeners: listen(3000)}
	var f Forwards
	if _, err := f.Sync(context.Background(), s, nil, func(string, ...any) {}); err != nil {
		t.Fatal(err)
	}
	s.listErr = errors.New("connection closed")
	st, err := f.Sync(context.Background(), s, nil, func(string, ...any) {})
	if err == nil || fmt.Sprint(st.Forwarded) != "[3000]" {
		t.Errorf("a failed listing: state %v, err %v", st, err)
	}
}

func TestSSHError(t *testing.T) {
	err := sshError(&run.Error{Cmd: "ssh -S sock -O forward ...", Err: errors.New("exit status 255"),
		Stderr: "mux_client_forward: forwarding request failed: Port forwarding failed\nmuxclient: master forward request failed"})
	if err.Error() != "forwarding request failed: Port forwarding failed" {
		t.Errorf("sshError = %q", err)
	}
	if sshError(nil) != nil {
		t.Error("sshError(nil) != nil")
	}
}

func TestSpec(t *testing.T) {
	for _, tt := range []struct {
		target, want string
	}{
		{"127.0.0.1", "127.0.0.1:3000:127.0.0.1:3000"},
		{"localhost", "127.0.0.1:3000:localhost:3000"},
		{"fd00::5", "127.0.0.1:3000:[fd00::5]:3000"},
	} {
		if got := spec(3000, tt.target); got != tt.want {
			t.Errorf("spec(%q) = %q, want %q", tt.target, got, tt.want)
		}
	}
}

// The ssh commands connect to the address the watcher saw (the Host entry may lag behind),
// and listing works without IPv6, where there's no /proc/net/tcp6.
func TestSSHCommands(t *testing.T) {
	sc := &run.Script{Rules: []run.Rule{{Prefix: "ssh", Out: "  sl  local_address rem_address   st\n   0: 00000000:0BB8 00000000:0000 0A\n"}}}
	s := SSH{R: sc, Alias: "regent-dev", Socket: "/s", IP: "192.168.64.9"}
	ls, err := s.Listeners(context.Background())
	if err != nil || len(ls) != 1 || ls[0].Port != 3000 {
		t.Fatalf("Listeners = %v, %v", ls, err)
	}
	line := sc.Lines()[0]
	for _, want := range []string{"HostName=192.168.64.9", "ProxyCommand=none", "cat /proc/net/tcp && { cat /proc/net/tcp6 2>/dev/null || true; }"} {
		if !strings.Contains(line, want) {
			t.Errorf("%q lacks %q", line, want)
		}
	}
}
