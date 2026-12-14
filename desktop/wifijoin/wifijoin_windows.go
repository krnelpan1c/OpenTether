//go:build windows

package wifijoin

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	wlanapi                       = windows.NewLazySystemDLL("wlanapi.dll")
	procWlanOpenHandle            = wlanapi.NewProc("WlanOpenHandle")
	procWlanCloseHandle           = wlanapi.NewProc("WlanCloseHandle")
	procWlanFreeMemory            = wlanapi.NewProc("WlanFreeMemory")
	procWlanEnumInterfaces        = wlanapi.NewProc("WlanEnumInterfaces")
	procWlanScan                  = wlanapi.NewProc("WlanScan")
	procWlanGetAvailableNetworks  = wlanapi.NewProc("WlanGetAvailableNetworkList")
	procWlanSetProfile            = wlanapi.NewProc("WlanSetProfile")
	procWlanConnect               = wlanapi.NewProc("WlanConnect")
	procWlanQueryInterface        = wlanapi.NewProc("WlanQueryInterface")
)

const (
	wlanClientVersionVista = 2

	wlanProfileAllUser = 0x00000000
	wlanProfileUser    = 0x00000002

	wlanConnectionModeProfile   = 0
	dot11BssTypeInfrastructure  = 1
	wlanIntfOpcodeCurrentConn   = 7
	wlanAvailableIncludeAllAdhc = 0x00000001
	wlanAvailableIncludeHidden  = 0x00000002
)

type dot11SSID struct {
	Length uint32
	SSID   [32]byte
}

type wlanInterfaceInfo struct {
	InterfaceGUID windows.GUID
	Description   [256]uint16
	State         uint32
}

type wlanInterfaceInfoList struct {
	NumberOfItems uint32
	Index         uint32
	InterfaceInfo [1]wlanInterfaceInfo
}

type wlanConnectionParameters struct {
	ConnectionMode    uint32
	Profile           *uint16
	Dot11SSID         *dot11SSID
	DesiredBSSIDList  uintptr
	Dot11BSSType      uint32
	Flags             uint32
}

type wlanAvailableNetwork struct {
	ProfileName              [256]uint16
	Dot11SSID                dot11SSID
	Dot11BSSType             uint32
	NumberOfBSSIDs           uint32
	NetworkConnectable       int32
	NotConnectableReason     uint32
	NumberOfPhyTypes         uint32
	Dot11PhyTypes            [8]uint32
	MorePhyTypes             int32
	SignalQuality            uint32
	SecurityEnabled          int32
	DefaultAuthAlgorithm     uint32
	DefaultCipherAlgorithm   uint32
	Flags                    uint32
	Reserved                 uint32
}

type wlanAvailableNetworkList struct {
	NumberOfItems uint32
	Index         uint32
	Network       [1]wlanAvailableNetwork
}

type wlanConnectionAttributes struct {
	State          uint32
	ConnectionMode uint32
	ProfileName    [256]uint16
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func buildWLANProfileXML(ssid, passphrase string) string {
	ssidHex := strings.ToUpper(hex.EncodeToString([]byte(ssid)))
	return fmt.Sprintf(`<?xml version="1.0"?>
<WLANProfile xmlns="http://www.microsoft.com/networking/WLAN/profile/v1">
  <name>%[1]s</name>
  <SSIDConfig>
    <SSID>
      <hex>%[2]s</hex>
      <name>%[1]s</name>
    </SSID>
    <nonBroadcast>true</nonBroadcast>
  </SSIDConfig>
  <connectionType>ESS</connectionType>
  <connectionMode>manual</connectionMode>
  <MSM>
    <security>
      <authEncryption>
        <authentication>WPA2PSK</authentication>
        <encryption>AES</encryption>
        <useOneX>false</useOneX>
      </authEncryption>
      <sharedKey>
        <keyType>passPhrase</keyType>
        <protected>false</protected>
        <keyMaterial>%[3]s</keyMaterial>
      </sharedKey>
    </security>
  </MSM>
</WLANProfile>`, xmlEscape(ssid), ssidHex, xmlEscape(passphrase))
}

func makeDot11SSID(ssid string) (dot11SSID, error) {
	if len(ssid) == 0 || len(ssid) > 32 {
		return dot11SSID{}, fmt.Errorf("invalid SSID length %d", len(ssid))
	}
	var out dot11SSID
	out.Length = uint32(len(ssid))
	copy(out.SSID[:], ssid)
	return out, nil
}

func openWlan() (windows.Handle, error) {
	if err := wlanapi.Load(); err != nil {
		return 0, fmt.Errorf("%w: %v", ErrUnsupported, err)
	}
	var negotiated uint32
	var handle windows.Handle
	r, _, _ := procWlanOpenHandle.Call(
		wlanClientVersionVista,
		0,
		uintptr(unsafe.Pointer(&negotiated)),
		uintptr(unsafe.Pointer(&handle)),
	)
	if r != 0 {
		return 0, fmt.Errorf("WlanOpenHandle failed: %w", windows.Errno(r))
	}
	return handle, nil
}

func closeWlan(h windows.Handle) {
	if h != 0 {
		_, _, _ = procWlanCloseHandle.Call(uintptr(h), 0)
	}
}

func enumInterfaces(h windows.Handle) ([]wlanInterfaceInfo, error) {
	var ptr *wlanInterfaceInfoList
	r, _, _ := procWlanEnumInterfaces.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&ptr)))
	if r != 0 {
		return nil, fmt.Errorf("WlanEnumInterfaces failed: %w", windows.Errno(r))
	}
	if ptr == nil {
		return nil, nil
	}
	defer procWlanFreeMemory.Call(uintptr(unsafe.Pointer(ptr)))

	n := int(ptr.NumberOfItems)
	if n == 0 {
		return nil, nil
	}
	src := unsafe.Slice(&ptr.InterfaceInfo[0], n)
	out := make([]wlanInterfaceInfo, n)
	copy(out, src)
	return out, nil
}

func networkVisible(h windows.Handle, guid *windows.GUID, ssid string) bool {
	var ptr *wlanAvailableNetworkList
	r, _, _ := procWlanGetAvailableNetworks.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(guid)),
		wlanAvailableIncludeAllAdhc|wlanAvailableIncludeHidden,
		0,
		uintptr(unsafe.Pointer(&ptr)),
	)
	if r != 0 || ptr == nil {
		return false
	}
	defer procWlanFreeMemory.Call(uintptr(unsafe.Pointer(ptr)))

	n := int(ptr.NumberOfItems)
	if n == 0 {
		return false
	}
	nets := unsafe.Slice(&ptr.Network[0], n)
	for i := range nets {
		l := int(nets[i].Dot11SSID.Length)
		if l == len(ssid) && l <= 32 && string(nets[i].Dot11SSID.SSID[:l]) == ssid {
			return true
		}
	}
	return false
}

func connect(ctx context.Context, ssid, passphrase string) error {
	dssid, err := makeDot11SSID(ssid)
	if err != nil {
		return err
	}
	h, err := openWlan()
	if err != nil {
		return err
	}
	defer closeWlan(h)

	ifaces, err := enumInterfaces(h)
	if err != nil {
		return err
	}
	if len(ifaces) == 0 {
		return errors.New("no Wi-Fi adapter found on this computer")
	}

	profileXML, err := windows.UTF16PtrFromString(buildWLANProfileXML(ssid, passphrase))
	if err != nil {
		return err
	}
	profileName, err := windows.UTF16PtrFromString(ssid)
	if err != nil {
		return err
	}

	// 1. Register (or update) the all-user WPA2-AES profile with
	// <nonBroadcast>true</nonBroadcast> on every Wi-Fi adapter first so
	// Windows actively probes for this SSID.
	var lastErr error
	var readyIfaces []windows.GUID
	for i := range ifaces {
		guid := ifaces[i].InterfaceGUID
		var reason uint32
		r, _, _ := procWlanSetProfile.Call(
			uintptr(h),
			uintptr(unsafe.Pointer(&guid)),
			wlanProfileAllUser,
			uintptr(unsafe.Pointer(profileXML)),
			0,
			1, // bOverwrite = TRUE
			0,
			uintptr(unsafe.Pointer(&reason)),
		)
		if r != 0 {
			r, _, _ = procWlanSetProfile.Call(
				uintptr(h),
				uintptr(unsafe.Pointer(&guid)),
				wlanProfileUser,
				uintptr(unsafe.Pointer(profileXML)),
				0,
				1,
				0,
				uintptr(unsafe.Pointer(&reason)),
			)
		}
		if r != 0 {
			lastErr = fmt.Errorf("WlanSetProfile failed (reason=0x%x): %w", reason, windows.Errno(r))
			continue
		}
		readyIfaces = append(readyIfaces, guid)
	}
	if len(readyIfaces) == 0 {
		if lastErr != nil {
			return lastErr
		}
		return errors.New("could not configure any Wi-Fi adapter")
	}

	// 2. Trigger a targeted active scan on every Wi-Fi adapter: Windows does
	// not refresh its cached BSSID list automatically while connected to
	// another Wi-Fi network, which caused `netsh wlan connect` to silently do
	// nothing until Windows Wi-Fi Settings was opened manually.
	for i := range readyIfaces {
		guid := readyIfaces[i]
		_, _, _ = procWlanScan.Call(
			uintptr(h),
			uintptr(unsafe.Pointer(&guid)),
			uintptr(unsafe.Pointer(&dssid)),
			0,
			0,
		)
	}

	// Wait briefly for the active scan to pick up the phone's Wi-Fi Direct
	// beacon (typically 1-2s; returns immediately as soon as seen).
	scanDeadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(scanDeadline) {
		found := false
		for i := range readyIfaces {
			guid := readyIfaces[i]
			if networkVisible(h, &guid, ssid) {
				found = true
				break
			}
		}
		if found {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(350 * time.Millisecond):
		}
	}

	// 3. Connect using the saved profile. Per Microsoft's WLAN_CONNECTION_PARAMETERS
	// specification, pDot11Ssid must be NULL for wlan_connection_mode_profile.
	connectedAny := false
	for i := range readyIfaces {
		guid := readyIfaces[i]
		params := wlanConnectionParameters{
			ConnectionMode: wlanConnectionModeProfile,
			Profile:        profileName,
			Dot11BSSType:   dot11BssTypeInfrastructure,
		}
		r, _, _ := procWlanConnect.Call(
			uintptr(h),
			uintptr(unsafe.Pointer(&guid)),
			uintptr(unsafe.Pointer(&params)),
			0,
		)
		if r != 0 {
			lastErr = fmt.Errorf("WlanConnect failed: %w", windows.Errno(r))
			continue
		}
		connectedAny = true
	}

	if !connectedAny && lastErr != nil {
		return lastErr
	}
	return nil
}

func currentNetwork() string {
	h, err := openWlan()
	if err != nil {
		return ""
	}
	defer closeWlan(h)

	ifaces, err := enumInterfaces(h)
	if err != nil {
		return ""
	}
	for i := range ifaces {
		guid := ifaces[i].InterfaceGUID
		var dataSize uint32
		var dataPtr *wlanConnectionAttributes
		var opcodeValType uint32
		r, _, _ := procWlanQueryInterface.Call(
			uintptr(h),
			uintptr(unsafe.Pointer(&guid)),
			wlanIntfOpcodeCurrentConn,
			0,
			uintptr(unsafe.Pointer(&dataSize)),
			uintptr(unsafe.Pointer(&dataPtr)),
			uintptr(unsafe.Pointer(&opcodeValType)),
		)
		if r != 0 || dataPtr == nil {
			continue
		}
		name := windows.UTF16ToString(dataPtr.ProfileName[:])
		_, _, _ = procWlanFreeMemory.Call(uintptr(unsafe.Pointer(dataPtr)))
		if name != "" {
			return name
		}
	}
	return ""
}

func reconnect(profile string) {
	if profile == "" {
		return
	}
	h, err := openWlan()
	if err != nil {
		return
	}
	defer closeWlan(h)

	ifaces, err := enumInterfaces(h)
	if err != nil {
		return
	}
	profileName, err := windows.UTF16PtrFromString(profile)
	if err != nil {
		return
	}
	for i := range ifaces {
		guid := ifaces[i].InterfaceGUID
		params := wlanConnectionParameters{
			ConnectionMode: wlanConnectionModeProfile,
			Profile:        profileName,
			Dot11BSSType:   dot11BssTypeInfrastructure,
		}
		_, _, _ = procWlanConnect.Call(
			uintptr(h),
			uintptr(unsafe.Pointer(&guid)),
			uintptr(unsafe.Pointer(&params)),
			0,
		)
	}
}
