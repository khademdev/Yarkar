//go:build windows

package provider

import (
	"syscall"
	"unsafe"
)

const (
	internetSettingsKey = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`

	hkeyCurrentUser = 0x80000001
	keyQueryValue   = 0x0001
	regSZ           = 1
	regDWORD        = 4
)

var (
	advapi32         = syscall.NewLazyDLL("advapi32.dll")
	regOpenKeyExW    = advapi32.NewProc("RegOpenKeyExW")
	regQueryValueExW = advapi32.NewProc("RegQueryValueExW")
	regCloseKey      = advapi32.NewProc("RegCloseKey")
)

// platformSystemProxy returns the Windows Internet Settings ProxyServer value
// when ProxyEnable=1. Missing values or registry errors (for example access
// denied) return "", which keeps the provider on a direct connection.
func platformSystemProxy() string {
	enabled, ok := readRegistryDWORD(internetSettingsKey, "ProxyEnable")
	if !ok || enabled == 0 {
		return ""
	}
	server, ok := readRegistryString(internetSettingsKey, "ProxyServer")
	if !ok {
		return ""
	}
	return server
}

func closeRegistryKey(handle syscall.Handle) {
	// The key handle is process-local and the close result cannot be acted on.
	_, _, _ = regCloseKey.Call(uintptr(handle))
}

func queryRegistryValue(handle syscall.Handle, name string) (typ uint32, data []byte, ok bool) {
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0, nil, false
	}
	var size uint32
	r1, _, _ := regQueryValueExW.Call(
		uintptr(handle),
		uintptr(unsafe.Pointer(namePtr)),
		0,
		uintptr(unsafe.Pointer(&typ)),
		0,
		uintptr(unsafe.Pointer(&size)),
	)
	if r1 != 0 || size == 0 || size > 1<<16 {
		return 0, nil, false
	}
	buf := make([]byte, size)
	r1, _, _ = regQueryValueExW.Call(
		uintptr(handle),
		uintptr(unsafe.Pointer(namePtr)),
		0,
		uintptr(unsafe.Pointer(&typ)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
	)
	if r1 != 0 {
		return 0, nil, false
	}
	return typ, buf[:size], true
}

func readRegistryDWORD(subkey, name string) (uint32, bool) {
	handle, ok := openRegistryKey(subkey)
	if !ok {
		return 0, false
	}
	defer closeRegistryKey(handle)
	typ, data, ok := queryRegistryValue(handle, name)
	if !ok || typ != regDWORD || len(data) < 4 {
		return 0, false
	}
	return uint32(data[0]) | uint32(data[1])<<8 | uint32(data[2])<<16 | uint32(data[3])<<24, true
}

func readRegistryString(subkey, name string) (string, bool) {
	handle, ok := openRegistryKey(subkey)
	if !ok {
		return "", false
	}
	defer closeRegistryKey(handle)
	typ, data, ok := queryRegistryValue(handle, name)
	if !ok || typ != regSZ || len(data) < 2 {
		return "", false
	}
	units := make([]uint16, len(data)/2)
	for i := range units {
		units[i] = uint16(data[2*i]) | uint16(data[2*i+1])<<8
	}
	return syscall.UTF16ToString(units), true
}

func openRegistryKey(subkey string) (syscall.Handle, bool) {
	path, err := syscall.UTF16PtrFromString(subkey)
	if err != nil {
		return 0, false
	}
	var handle syscall.Handle
	r1, _, _ := regOpenKeyExW.Call(
		uintptr(hkeyCurrentUser),
		uintptr(unsafe.Pointer(path)),
		0,
		keyQueryValue,
		uintptr(unsafe.Pointer(&handle)),
	)
	if r1 != 0 {
		return 0, false
	}
	return handle, true
}
