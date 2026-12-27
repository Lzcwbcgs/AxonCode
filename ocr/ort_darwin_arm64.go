//go:build darwin && arm64

package ocr

const ortLibName = "onnxruntime_arm64.dylib"

var currentORT = ortPackage{
	url:           "https://github.com/microsoft/onnxruntime/releases/download/v1.24.4/onnxruntime-osx-arm64-1.24.4.tgz",
	member:        "onnxruntime-osx-arm64-1.24.4/lib/libonnxruntime.1.24.4.dylib",
	archiveSHA256: "93787795f47e1eee369182e43ed51b9e5da0878ab0346aecf4258979b8bba989",
	librarySHA256: "872533f130f1839a5bc01788ddb4f75c83a189763441ba1178788ed965449289",
	librarySize:   35418600,
}
