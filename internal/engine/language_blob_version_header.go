package engine

import (
	"bytes"
	"encoding/binary"
	"fmt"
)

// BlobRuntimeVersion says which grammar files this version of gotreesitter can
// read: those whose LanguageBlobInfo.MinRuntimeVersion is not higher. It rises
// when a file can hold something that an older version would read wrongly. A new
// file asks for the lowest version that knows everything in it.
//
// It is not Language.LanguageVersion, the version of the tree-sitter tables
// (13 to 15).
const BlobRuntimeVersion uint32 = 2

const baseBlobRuntimeVersion uint32 = 1

// languageBlobVersionHeaderMagic starts a grammar file with a version header.
// Versions of gotreesitter that do not know the header refuse such a file,
// because it starts neither as gzip data nor as their own envelope does.
var languageBlobVersionHeaderMagic = [8]byte{'G', 'T', 'S', 'V', 'E', 'R', '1', 0}

const (
	languageBlobVersionHeaderSchemaVersionOffset       = len(languageBlobVersionHeaderMagic)
	languageBlobVersionHeaderMinRuntimeVersionOffset   = languageBlobVersionHeaderSchemaVersionOffset + 2
	languageBlobVersionHeaderGeneratorVersionLenOffset = languageBlobVersionHeaderMinRuntimeVersionOffset + 4
	languageBlobVersionHeaderFixedPrefixSize           = languageBlobVersionHeaderGeneratorVersionLenOffset + 2
	// languageBlobVersionHeaderSchemaVersion is the version of the header
	// itself. It changes only when the layout of its bytes does.
	languageBlobVersionHeaderSchemaVersion = uint16(1)
)

// LanguageBlobInfo describes the version metadata recorded in a grammar
// blob's header, or the fact that the blob (or the in-memory Language) has
// none. See Language.BlobInfo.
type LanguageBlobInfo struct {
	// HasHeader is true when LoadLanguage found and validated a version
	// header on this blob.
	HasHeader bool
	// SchemaVersion is the blob header's own format version. Zero when
	// HasHeader is false.
	SchemaVersion uint16
	// GeneratorVersion identifies the tool and version that produced the
	// blob, e.g. "ts2go" or "grammargen". Empty when HasHeader is false or
	// the header did not set it.
	GeneratorVersion string
	// MinRuntimeVersion is the minimum BlobRuntimeVersion this runtime must
	// implement to load the blob correctly. Zero when HasHeader is false.
	MinRuntimeVersion uint32
}

// wrapLanguageBlobVersionHeader puts the version header before the rest of a
// grammar file.
func wrapLanguageBlobVersionHeader(payload []byte, minRuntimeVersion uint32, generatorVersion string) ([]byte, error) {
	if len(generatorVersion) > 0xFFFF {
		return nil, fmt.Errorf("wrap language blob version header: generator version string too long (%d bytes)", len(generatorVersion))
	}
	genBytes := []byte(generatorVersion)
	out := make([]byte, languageBlobVersionHeaderFixedPrefixSize+len(genBytes)+len(payload))
	copy(out, languageBlobVersionHeaderMagic[:])
	binary.BigEndian.PutUint16(out[languageBlobVersionHeaderSchemaVersionOffset:languageBlobVersionHeaderMinRuntimeVersionOffset], languageBlobVersionHeaderSchemaVersion)
	binary.BigEndian.PutUint32(out[languageBlobVersionHeaderMinRuntimeVersionOffset:languageBlobVersionHeaderGeneratorVersionLenOffset], minRuntimeVersion)
	binary.BigEndian.PutUint16(out[languageBlobVersionHeaderGeneratorVersionLenOffset:languageBlobVersionHeaderFixedPrefixSize], uint16(len(genBytes)))
	pos := languageBlobVersionHeaderFixedPrefixSize
	pos += copy(out[pos:], genBytes)
	copy(out[pos:], payload)
	return out, nil
}

// unwrapLanguageBlobVersionHeader returns what follows the version header, and
// what the header says. It returns data without such a header, from before
// v0.54.0, as it is, with info.HasHeader false. It refuses a file that needs a
// newer version of gotreesitter.
func unwrapLanguageBlobVersionHeader(data []byte) (payload []byte, info LanguageBlobInfo, err error) {
	if !bytes.HasPrefix(data, languageBlobVersionHeaderMagic[:]) {
		return data, LanguageBlobInfo{}, nil
	}
	if len(data) < languageBlobVersionHeaderFixedPrefixSize {
		return nil, LanguageBlobInfo{}, fmt.Errorf("unwrap language blob version header: truncated header: got %d bytes, need at least %d", len(data), languageBlobVersionHeaderFixedPrefixSize)
	}

	schemaVersion := binary.BigEndian.Uint16(data[languageBlobVersionHeaderSchemaVersionOffset:languageBlobVersionHeaderMinRuntimeVersionOffset])
	if schemaVersion != languageBlobVersionHeaderSchemaVersion {
		return nil, LanguageBlobInfo{}, fmt.Errorf("unwrap language blob version header: unsupported header schema version %d", schemaVersion)
	}
	minRuntimeVersion := binary.BigEndian.Uint32(data[languageBlobVersionHeaderMinRuntimeVersionOffset:languageBlobVersionHeaderGeneratorVersionLenOffset])
	genLen := int(binary.BigEndian.Uint16(data[languageBlobVersionHeaderGeneratorVersionLenOffset:languageBlobVersionHeaderFixedPrefixSize]))

	if len(data) < languageBlobVersionHeaderFixedPrefixSize+genLen {
		return nil, LanguageBlobInfo{}, fmt.Errorf("unwrap language blob version header: truncated generator version: got %d bytes, need at least %d", len(data), languageBlobVersionHeaderFixedPrefixSize+genLen)
	}
	generatorVersion := string(data[languageBlobVersionHeaderFixedPrefixSize : languageBlobVersionHeaderFixedPrefixSize+genLen])
	rest := data[languageBlobVersionHeaderFixedPrefixSize+genLen:]

	if minRuntimeVersion > BlobRuntimeVersion {
		return nil, LanguageBlobInfo{}, fmt.Errorf(
			"unwrap language blob version header: blob requires runtime version >= %d, this runtime implements version %d -- upgrade gotreesitter to load it",
			minRuntimeVersion, BlobRuntimeVersion)
	}

	return rest, LanguageBlobInfo{
		HasHeader:         true,
		SchemaVersion:     schemaVersion,
		MinRuntimeVersion: minRuntimeVersion,
		GeneratorVersion:  generatorVersion,
	}, nil
}
