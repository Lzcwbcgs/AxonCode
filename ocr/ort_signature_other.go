//go:build !windows

package ocr

func verifyORTLibrary(string) (func(), error) {
	return func() {}, nil
}
