package ocr

import ort "github.com/getcharzp/onnxruntime_purego"

// OpenORTEngine is the common loading path for OCR and the semantic router.
func OpenORTEngine(path string) (*ort.Engine, error) {
	release, err := verifyORTLibrary(path)
	if err != nil {
		return nil, err
	}
	defer release()
	return ort.NewEngine(path)
}
