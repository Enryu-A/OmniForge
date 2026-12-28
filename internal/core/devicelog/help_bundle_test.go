package devicelog

import (
	"strings"
	"testing"
)

func TestSELinuxRiskAnnotationBootTimelineAndRedaction(t *testing.T) {
	ext := &SELinuxPolicyExtract{
		Rules: []SELinuxAllowRule{
			{SourceContext: "hal_camera", TargetContext: "unlabeled", TClass: "file", Permissions: []string{"read"}},
			{SourceContext: "vendor_init", TargetContext: "system_data_file", TClass: "dir", Permissions: []string{"search"}},
			{SourceContext: "hal_audio", TargetContext: "audio_device", TClass: "chr_file", Permissions: []string{"ioctl"}},
		},
	}
	AnnotateSELinuxRisk(ext)
	if ext.Rules[0].RiskLevel != "high" || ext.Rules[1].RiskLevel != "medium" || ext.Rules[2].RiskLevel != "low" {
		t.Fatalf("unexpected SELinux risk levels: %+v", ext.Rules)
	}

	lines := []ParsedLine{
		{ID: 101, Timestamp: "12-28 10:00:00.000", Tag: "init", Message: "init first stage started"},
		{ID: 102, Timestamp: "12-28 10:00:02.500", Tag: "Zygote", Message: "startZygote"},
		{ID: 103, Timestamp: "12-28 10:00:06.000", Tag: "SystemServer", Message: "Entered the Android system server"},
		{ID: 104, Timestamp: "12-28 10:00:12.000", Tag: "init", Message: "sys.boot_completed=1"},
		{ID: 105, Timestamp: "12-28 10:00:12.100", Tag: "auditd", Raw: "type=1400 audit(0.0:9): avc:  denied  { read } for scontext=u:r:hal_camera:s0 tcontext=u:object_r:unlabeled:s0 tclass=file", Message: "avc:  denied  { read }"},
	}
	tl := AnalyzeBootTimeline(lines)
	if len(tl) != 4 || tl[3].OffsetMs != 12000 || tl[1].DeltaMs != 2500 || tl[0].LineID != 101 {
		t.Fatalf("unexpected boot timeline: %+v", tl)
	}
	se := ExtractSELinuxPolicy(lines)
	if se.UniqueRules != 1 {
		t.Fatalf("expected double-space kernel avc:  denied to be extracted, got %+v", se)
	}

	raw := `ro.serialno=ABCD123456 user=C:\Users\alice\Desktop posix=C:/Users/bob/proj mail=test@example.com ip=192.168.1.99 mac=AA:BB:CC:DD:EE:FF imei=861234567890123`
	redacted := RedactSensitiveLogText(raw)
	for _, secret := range []string{"ABCD123456", "alice", "bob", "test@example.com", "192.168.1.99", "AA:BB:CC:DD:EE:FF", "861234567890123"} {
		if strings.Contains(redacted, secret) {
			t.Fatalf("secret %q leaked in redacted output: %s", secret, redacted)
		}
	}

	md := BuildRedactedHelpBundleMarkdown(&DeviceInfo{Brand: "Xiaomi", Model: "14"}, AnalyzeLines(lines))
	if !strings.Contains(md, "OmniForge 脱敏排错求助报告") || !strings.Contains(md, "开机阶段耗时瀑布流") {
		t.Fatalf("help bundle markdown missing expected sections:\n%s", md)
	}
}
