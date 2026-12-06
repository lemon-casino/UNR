package reims

import (
	"strings"
	"testing"
)

func TestMergeAndStripProvisionArgs(t *testing.T) {
	base := `-cpu host -drive id=reimshelp,if=none,format=raw,readonly=on,file=C:/cache/helper.img -device usb-storage,id=reimshelp-dev,drive=reimshelp,bus=xhci.0`
	merged := MergeProvisionArgs(base, `C:\Users\Lemon\My VMs\mac,1\.lemon-unr-provision.img`)
	if !strings.Contains(merged, `id=reimsprov,if=none,format=raw,readonly=on,file=C:/Users/Lemon/My VMs/mac,,1/.lemon-unr-provision.img`) {
		t.Fatalf("unexpected merged provision args: %s", merged)
	}
	if !strings.Contains(merged, `-device usb-storage,id=reimsprov-dev,drive=reimsprov,bus=xhci.0`) {
		t.Fatalf("missing usb-storage provision device: %s", merged)
	}
	// Idempotent replacement.
	replaced := MergeProvisionArgs(merged, `D:/vms/vm2/.lemon-unr-provision.img`)
	if strings.Count(replaced, "id=reimsprov,") != 1 || strings.Count(replaced, "id=reimsprov-dev,") != 1 {
		t.Fatalf("MergeProvisionArgs not idempotent: %s", replaced)
	}
	if !strings.Contains(replaced, "id=reimshelp,") {
		t.Fatalf("MergeProvisionArgs disturbed REIMSHELP args: %s", replaced)
	}
	// Stripping leaves base intact.
	stripped := StripProvisionArgs(replaced)
	if stripped != base {
		t.Fatalf("StripProvisionArgs() = %q, want %q", stripped, base)
	}
}
