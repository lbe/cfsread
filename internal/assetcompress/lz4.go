package assetcompress

import (
	"bytes"

	lz4pkg "github.com/pierrec/lz4/v4"
)

// EncodeLZ4 encodes one LZ4 frame using the legacy command's writer settings.
func EncodeLZ4(data []byte) ([]byte, error) {
	return EncodeLZ4WithOptions(data)
}

// EncodeLZ4WithOptions encodes one LZ4 frame with the supplied writer options.
func EncodeLZ4WithOptions(data []byte, options ...lz4pkg.Option) ([]byte, error) {
	var buf bytes.Buffer
	writer := lz4pkg.NewWriter(&buf)
	if len(options) > 0 {
		if err := writer.Apply(options...); err != nil {
			return nil, err
		}
	}
	if _, err := writer.Write(data); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
