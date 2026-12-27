//go:build darwin && amd64

package ocr

const ortLibName = "onnxruntime_amd64.dylib"

// Microsoft 从 1.24 起不再发布 Intel Mac 包。当前 Go 绑定请求 ORT API 23。
var currentORT = ortPackage{
	url:           "https://github.com/microsoft/onnxruntime/releases/download/v1.23.2/onnxruntime-osx-x86_64-1.23.2.tgz",
	member:        "onnxruntime-osx-x86_64-1.23.2/lib/libonnxruntime.1.23.2.dylib",
	archiveSHA256: "d10359e16347b57d9959f7e80a225a5b4a66ed7d7e007274a15cae86836485a6",
	librarySHA256: "8c9c78de65ea3786f987c0d980e9c1b13a3a5fbc6b3e2965ba05b450e6e4c054",
	librarySize:   39742608,
}
