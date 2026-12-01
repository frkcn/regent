package main

import "testing"

func TestStatusSeqIsOSC7501WithBase64Message(t *testing.T) {
	got := statusSeq("done", "dev is ready")
	if want := "\x1b]7501;state=done:app=regent:msg=ZGV2IGlzIHJlYWR5\x07"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
