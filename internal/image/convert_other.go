//go:build !darwin

package image

// readConvertibleFile is the macOS hook that reads a HEIC/HEIF or TIFF file
// through sips. Nowhere else can those files be read, so the plain read
// reports the format.
func readConvertibleFile(string) (Image, error) {
	return Image{}, errNotConvertible
}
