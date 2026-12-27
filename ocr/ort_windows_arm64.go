//go:build windows && arm64

package ocr

const ortLibName = "onnxruntime.dll"

var currentORT = ortPackage{
	url:    "https://github.com/microsoft/onnxruntime/releases/download/v1.24.4/onnxruntime-win-arm64-1.24.4.zip",
	member: "onnxruntime-win-arm64-1.24.4/lib/onnxruntime.dll",
}
