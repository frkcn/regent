package tailnet

import (
	"encoding/json"
	"strings"
	"testing"
)

func audit(t *testing.T, policy string) []Finding {
	t.Helper()
	var p Policy
	if err := json.Unmarshal([]byte(policy), &p); err != nil {
		t.Fatal(err)
	}
	return p.Audit("tag:regent")
}

func has(fs []Finding, s string) bool {
	for _, f := range fs {
		if strings.Contains(f.What, s) {
			return true
		}
	}
	return false
}

func TestAuditRecommendedPolicyIsClean(t *testing.T) {
	fs := audit(t, `{"tagOwners":{"tag:regent":["autogroup:admin"]},
		"grants":[{"src":["ada@example.com"],"dst":["tag:regent"],"ip":["tcp:443"]},
		          {"src":["autogroup:member"],"dst":["autogroup:self"],"ip":["*"]}]}`)
	if len(fs) != 0 {
		t.Errorf("findings = %+v", fs)
	}
}

func TestAuditAllowAll(t *testing.T) {
	fs := audit(t, `{"tagOwners":{"tag:regent":["autogroup:admin"]},
		"acls":[{"action":"accept","src":["*"],"dst":["*:*"]}]}`)
	if !has(fs, "allows all traffic") {
		t.Errorf("allow-all not found: %+v", fs)
	}
	if fs := audit(t, `{}`); !has(fs, "allows all traffic") || !has(fs, "tagOwners") {
		t.Errorf("empty policy (default allow-all): %+v", fs)
	}
}

func TestAuditDevicesAndOutbound(t *testing.T) {
	fs := audit(t, `{"tagOwners":{"tag:regent":["autogroup:admin"]},
		"acls":[{"action":"accept","src":["tag:ci","tag:regent"],"dst":["tag:regent:443"]},
		        {"action":"accept","src":["tag:regent"],"dst":["tag:db:5432"]}]}`)
	if !has(fs, "tag:ci, tag:regent") || !has(fs, "one environment can control the others") {
		t.Errorf("tag sources not found: %+v", fs)
	}
	if !has(fs, "can reach other devices") {
		t.Errorf("outbound not found: %+v", fs)
	}
}

func TestAuditMissingTagOwner(t *testing.T) {
	fs := audit(t, `{"tagOwners":{"tag:ci":["autogroup:admin"]},"grants":[{"src":["ada@example.com"],"dst":["tag:regent"]}]}`)
	if !has(fs, "not in tagOwners") || len(fs) != 1 {
		t.Errorf("findings = %+v", fs)
	}
}
