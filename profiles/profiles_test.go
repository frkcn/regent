package profiles

import (
	"reflect"
	"strings"
	"testing"
)

func ids(fs []Feature) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.ID)
	}
	return out
}

func TestResolveAddsDependenciesFirstInStableOrder(t *testing.T) {
	got, err := Resolve([]string{"gemini-cli", "claude-code", "codex"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"node", "claude-code", "codex", "gemini-cli"}
	if !reflect.DeepEqual(ids(got), want) {
		t.Fatalf("Resolve = %v, want %v", ids(got), want)
	}
}

func TestResolveWithoutNodeAgents(t *testing.T) {
	got, err := Resolve([]string{"opencode", "claude-code"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"claude-code", "opencode"}; !reflect.DeepEqual(ids(got), want) {
		t.Fatalf("Resolve = %v, want %v", ids(got), want)
	}
}

func TestParseList(t *testing.T) {
	got, err := ParseList(" claude, gemini ,codex")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"claude-code", "gemini-cli", "codex"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseList = %v, want %v", got, want)
	}
	for _, s := range []string{"", "none"} {
		if got, err := ParseList(s); err != nil || len(got) != 0 || got == nil {
			t.Fatalf("ParseList(%q) = %#v, %v; want empty non-nil", s, got, err)
		}
	}
	if _, err := ParseList("node"); err == nil {
		t.Fatal("hidden feature node accepted as an agent")
	}
	if _, err := ParseList("nope"); err == nil {
		t.Fatal("unknown agent accepted")
	}
}

func TestImageTagDependsOnSelectionNotOrder(t *testing.T) {
	p, _ := Get("linux")
	a, _ := Resolve([]string{"codex", "claude-code"})
	b, _ := Resolve([]string{"claude-code", "codex"})
	c, _ := Resolve([]string{"claude-code"})
	ia, _ := p.Image(a)
	ib, _ := p.Image(b)
	ic, _ := p.Image(c)
	if ia != ib {
		t.Fatalf("same selection, different images: %s %s", ia, ib)
	}
	if ia == ic {
		t.Fatalf("different selections, same image %s", ia)
	}
}

func TestContainerfileGetsOneLayerPerFeature(t *testing.T) {
	fs, _ := Resolve([]string{"codex"})
	out := withFeatures("FROM x\n"+featureMarker+"\nENTRYPOINT [\"y\"]\n", fs)
	for _, want := range []string{
		"COPY features/node.sh /opt/regent/features/node.sh",
		"RUN bash -l /opt/regent/features/codex.sh",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Containerfile missing %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "node.sh") > strings.Index(out, "codex.sh") {
		t.Error("node must be installed before codex")
	}
	if !strings.HasSuffix(strings.TrimSpace(out), `ENTRYPOINT ["y"]`) {
		t.Error("features must be inserted before the entrypoint")
	}
}

func TestEveryFeatureHasAScript(t *testing.T) {
	p, _ := Get("linux")
	for _, f := range Features {
		if _, err := files.ReadFile(featurePath(p, f.ID)); err != nil {
			t.Errorf("%s: %v", f.ID, err)
		}
	}
}
