//go:build !windows

package ocr

func describeORTLoadError(err error) error { return err }
