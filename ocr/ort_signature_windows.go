package ocr

import (
	"fmt"
	"os"
	"unsafe"

	ort "github.com/getcharzp/onnxruntime_purego"

	"golang.org/x/sys/windows"
)

var (
	wintrust       = windows.NewLazySystemDLL("wintrust.dll")
	providerData   = wintrust.NewProc("WTHelperProvDataFromStateData")
	providerSigner = wintrust.NewProc("WTHelperGetProvSignerFromChain")
	providerCert   = wintrust.NewProc("WTHelperGetProvCertFromChain")
)

// Hold the file open without write or delete sharing from signature check through load.
func verifyORTLibrary(path string) (func(), error) {
	filename, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(filename, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, fmt.Errorf("打开 ONNX Runtime DLL 以验证签名: %w", err)
	}
	release := func() { _ = windows.CloseHandle(handle) }
	if err := verifyMicrosoftSignature(filename, handle); err != nil {
		release()
		return nil, fmt.Errorf("ONNX Runtime DLL 签名验证失败: %w", err)
	}
	return release, nil
}

func verifyMicrosoftSignature(filename *uint16, handle windows.Handle) error {
	file := windows.WinTrustFileInfo{
		Size:     uint32(unsafe.Sizeof(windows.WinTrustFileInfo{})),
		FilePath: filename,
		File:     handle,
	}
	data := windows.WinTrustData{
		Size:                            uint32(unsafe.Sizeof(windows.WinTrustData{})),
		UIChoice:                        windows.WTD_UI_NONE,
		RevocationChecks:                windows.WTD_REVOKE_WHOLECHAIN,
		UnionChoice:                     windows.WTD_CHOICE_FILE,
		FileOrCatalogOrBlobOrSgnrOrCert: unsafe.Pointer(&file),
		StateAction:                     windows.WTD_STATEACTION_VERIFY,
		ProvFlags:                       windows.WTD_CACHE_ONLY_URL_RETRIEVAL | windows.WTD_REVOCATION_CHECK_CHAIN_EXCLUDE_ROOT,
	}
	action := &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2
	err := windows.WinVerifyTrustEx(windows.InvalidHWND, action, &data)
	defer func() {
		data.StateAction = windows.WTD_STATEACTION_CLOSE
		_ = windows.WinVerifyTrustEx(windows.InvalidHWND, action, &data)
	}()
	if err != nil {
		return err
	}

	provider, _, _ := providerData.Call(uintptr(data.StateData))
	if provider == 0 {
		return fmt.Errorf("无法读取 Authenticode 验证状态")
	}
	signer, _, _ := providerSigner.Call(provider, 0, 0, 0)
	if signer == 0 {
		return fmt.Errorf("无法读取 Authenticode 签名者")
	}
	certificate, _, _ := providerCert.Call(signer, 0)
	if certificate == 0 {
		return fmt.Errorf("无法读取 Authenticode 签名证书")
	}
	// The first two fields of CRYPT_PROVIDER_CERT are cbStruct and pCert.
	// Windows owns this pointer until WinVerifyTrust closes the state.
	type certificateHeader struct {
		size uint32
		cert *windows.CertContext
	}
	header := *(**certificateHeader)(unsafe.Pointer(&certificate))
	if header.cert == nil {
		return fmt.Errorf("缺少 Authenticode 签名证书")
	}
	var name [256]uint16
	n := windows.CertGetNameString(header.cert, windows.CERT_NAME_SIMPLE_DISPLAY_TYPE, 0, nil, &name[0], uint32(len(name)))
	if n <= 1 || windows.UTF16ToString(name[:]) != "Microsoft Corporation" {
		return fmt.Errorf("ONNX Runtime DLL 的 Authenticode 签名者不是 Microsoft Corporation")
	}
	return nil
}

func (ortPackage) checkCache(path string) error {
	_, err := os.Stat(path)
	return err
}

func (pkg ortPackage) extract(archive, dest string) error {
	return extractFromZip(archive, pkg.member, dest)
}

func (ortPackage) load(path string, load ortLoader) (*ort.Engine, error) {
	release, err := verifyORTLibrary(path)
	if err != nil {
		return nil, err
	}
	defer release()
	return load(path)
}
