//go:build windows

package wifijoin

import (
	"strings"
	"testing"
	"unsafe"
)

func TestWlanStructLayouts(t *testing.T) {
	if got := unsafe.Sizeof(dot11SSID{}); got != 36 {
		t.Fatalf("dot11SSID size = %d, want 36", got)
	}
	if got := unsafe.Sizeof(wlanInterfaceInfo{}); got != 532 {
		t.Fatalf("wlanInterfaceInfo size = %d, want 532", got)
	}
	if got := unsafe.Sizeof(wlanAvailableNetwork{}); got != 628 {
		t.Fatalf("wlanAvailableNetwork size = %d, want 628", got)
	}
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(wlanConnectionParameters{}); got != 40 {
			t.Fatalf("wlanConnectionParameters size = %d, want 40", got)
		}
	}
}

func TestBuildWLANProfileXML(t *testing.T) {
	xml := buildWLANProfileXML("DIRECT-OT-AB12CD", "secret&pass<1>")
	for _, want := range []string{
		"<name>DIRECT-OT-AB12CD</name>",
		"<hex>4449524543542D4F542D414231324344</hex>",
		"<nonBroadcast>true</nonBroadcast>",
		"<keyMaterial>secret&amp;pass&lt;1&gt;</keyMaterial>",
	} {
		if !strings.Contains(xml, want) {
			t.Errorf("profile XML missing %q:\n%s", want, xml)
		}
	}
}
