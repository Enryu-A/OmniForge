package devicelog

import (
	"strings"
	"testing"
)

func TestExtractSELinuxPolicyAndPortingDiagnostics(t *testing.T) {
	lines := []ParsedLine{
		{
			Raw:     `12-28 10:00:01.001 512 512 W auditd : avc: denied { read } for scontext=u:r:system_server:s0 tcontext=u:object_r:vendor_file:s0 tclass=file permissive=1`,
			Message: `avc: denied { read } for scontext=u:r:system_server:s0 tcontext=u:object_r:vendor_file:s0 tclass=file permissive=1`,
		},
		{
			Raw:     `12-28 10:00:01.002 512 512 W auditd : avc: denied { open getattr } for scontext=u:r:system_server:s0 tcontext=u:object_r:vendor_file:s0 tclass=file permissive=1`,
			Message: `avc: denied { open getattr } for scontext=u:r:system_server:s0 tcontext=u:object_r:vendor_file:s0 tclass=file permissive=1`,
		},
		{
			Raw:     `12-28 10:00:02.000 300 300 E fs_mgr : Failed to mount /vendor: shared_blocks read-only`,
			Message: `Failed to mount /vendor: shared_blocks read-only`,
		},
		{
			Raw:     `12-28 10:00:03.000 400 400 E ServiceManager : Waiting for service 'package_native'...`,
			Message: `Waiting for service 'package_native'...`,
		},
	}

	se := ExtractSELinuxPolicy(lines)
	if se.TotalDenials != 2 || se.UniqueRules != 1 {
		t.Fatalf("expected 2 denials merged into 1 rule, got %+v", se)
	}
	if !strings.Contains(se.PolicyText, "allow system_server vendor_file:file { getattr open read };") {
		t.Fatalf("unexpected merged policy text:\n%s", se.PolicyText)
	}

	hints := DetectPortingDiagnostics(lines)
	foundIDs := map[string]bool{}
	for _, h := range hints {
		foundIDs[h.ID] = true
	}
	for _, want := range []string{"fs_mgr_mount_shared_blocks", "servicemanager_odm_dep", "selinux_avc_denials"} {
		if !foundIDs[want] {
			t.Fatalf("expected diagnostic hint %q, got %+v", want, hints)
		}
	}
}
