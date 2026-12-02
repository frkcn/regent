package main

import (
	"io"
	"testing"

	"github.com/spf13/cobra"
)

func TestRequireSubcommands(t *testing.T) {
	newRoot := func() *cobra.Command {
		root := &cobra.Command{Use: "regent", SilenceErrors: true, SilenceUsage: true}
		group := &cobra.Command{Use: "snapshot"}
		group.AddCommand(&cobra.Command{Use: "create", RunE: func(*cobra.Command, []string) error { return nil }})
		root.AddCommand(group)
		root.SetOut(io.Discard)
		requireSubcommands(root)
		return root
	}
	for _, tt := range []struct {
		args    []string
		wantErr bool
	}{
		{[]string{"bogus"}, true},
		{[]string{"snapshot", "save", "dev", "x"}, true},
		{[]string{"snapshot"}, false},
		{[]string{}, false},
		{[]string{"snapshot", "create"}, false},
	} {
		root := newRoot()
		root.SetArgs(tt.args)
		if err := root.Execute(); (err != nil) != tt.wantErr {
			t.Errorf("regent %v: err = %v, want error %v", tt.args, err, tt.wantErr)
		}
	}
}
