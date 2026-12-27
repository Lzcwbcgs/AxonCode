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
	engine, err := currentORT.load(path, ort.NewEngine)
	return engine, describeORTLoadError(err)
}

type ortLoader func(string) (*ort.Engine, error)
