package ocr

import (
	"path/filepath"

	ort "github.com/getcharzp/onnxruntime_purego"
)

// OpenORTEngine is the common loading path for OCR and the semantic router.
func OpenORTEngine(path string) (*ort.Engine, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	release, err := verifyORTLibrary(path)
	if err != nil {
		return nil, err
	}
	defer release()
	engine, err := ort.NewEngine(path)
	return engine, describeORTLoadError(err)
}
