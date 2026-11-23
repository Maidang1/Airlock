package photoprivacy

import (
	"archive/tar"
	"errors"
	"io"
)

// CleanArchive filters incoming clipboard files before any guest importer
// sees them. Outbound archives and the source files remain byte-for-byte intact.
func CleanArchive(output io.Writer, input io.Reader) error {
	reader := tar.NewReader(input)
	writer := tar.NewWriter(output)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			return writer.Close()
		}
		if err != nil {
			return err
		}
		// A sender may supply filesystem extended attributes in PAX records.
		// Retain the resolved name and size, and let tar regenerate these fields.
		header.PAXRecords = nil
		header.Xattrs = nil
		var body io.Reader = reader
		switch header.Typeflag {
		case tar.TypeDir:
		case tar.TypeReg, tar.TypeRegA:
			if header.Size > 2<<30 {
				return errors.New("每个文件不能超过 2 GB")
			}
			body, header.Size, err = Prepare(header.Name, reader, header.Size)
			if err != nil {
				return err
			}
		default:
			return errors.New("剪贴板仅支持普通文件和目录")
		}
		if err = writer.WriteHeader(header); err != nil {
			return err
		}
		if _, err = io.CopyN(writer, body, header.Size); err != nil {
			return err
		}
	}
}
