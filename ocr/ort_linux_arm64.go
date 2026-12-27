//go:build linux && arm64

package ocr

const ortLibName = "onnxruntime_arm64.so"

var currentORT = ortPackage{
	url:           "https://github.com/microsoft/onnxruntime/releases/download/v1.24.4/onnxruntime-linux-aarch64-1.24.4.tgz",
	member:        "onnxruntime-linux-aarch64-1.24.4/lib/libonnxruntime.so.1.24.4",
	archiveSHA256: "866109a9248d057671a039b9d725be4bd86888e3754140e6701ec621be9d4d7e",
	librarySHA256: "52b2a0e75e79468404284fec38ad5ee1a7a996232274f5e1b84f3e793fb07554",
	librarySize:   18625376,
}
