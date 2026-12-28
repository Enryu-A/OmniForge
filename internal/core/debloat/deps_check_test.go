package debloat

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCheckRemovalDependenciesDetectsUADAndXMLRefs(t *testing.T) {
	wt := t.TempDir()
	permDir := filepath.Join(wt, "etc", "permissions")
	_ = os.MkdirAll(permDir, 0o755)
	_ = os.WriteFile(filepath.Join(permDir, "privapp.xml"), []byte(`<permissions><privapp-permissions package="com.vendor.core.helper"/></permissions>`), 0o644)

	apps := []AppItem{
		{
			RelPath:     "priv-app/CoreHelper",
			PackageName: "com.vendor.core.helper",
			DisplayName: "CoreHelper",
		},
		{
			RelPath:      "app/Camera",
			PackageName:  "com.vendor.camera",
			DisplayName:  "Camera",
			Dependencies: []string{"com.vendor.core.helper"},
		},
	}

	rep := CheckRemovalDependencies(wt, []string{"priv-app/CoreHelper"}, apps)
	if rep.ConflictCount != 1 || len(rep.Conflicts) != 1 {
		t.Fatalf("expected 1 conflict, got %+v", rep)
	}
	if len(rep.Conflicts[0].ReferencedBy) < 2 {
		t.Fatalf("expected both UAD dependent and XML permission reference, got %+v", rep.Conflicts[0].ReferencedBy)
	}
}
