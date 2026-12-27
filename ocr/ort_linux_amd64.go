//go:build linux && amd64

package ocr

const ortLibName = "onnxruntime_amd64.so"

var currentORT = ortPackage{
	url:           "https://github.com/microsoft/onnxruntime/releases/download/v1.24.4/onnxruntime-linux-x64-1.24.4.tgz",
	member:        "onnxruntime-linux-x64-1.24.4/lib/libonnxruntime.so.1.24.4",
	archiveSHA256: "3a211fbea252c1e66290658f1b735b772056149f28321e71c308942cdb54b747",
	librarySHA256: "d132535d051344ff5c64c9c200004150559049a81ed330eb4422c1962fb6b7e4",
	librarySize:   22159232,
}
