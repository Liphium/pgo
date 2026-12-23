package checker

// PureStdlibPackages lists Go standard library packages with no external side effects that are always allowed without AllowLib.
var PureStdlibPackages = map[string]bool{
	"bytes":           true,
	"cmp":             true,
	"container/heap":  true,
	"container/list":  true,
	"container/ring":  true,
	"encoding/ascii85": true,
	"encoding/base32": true,
	"encoding/base64": true,
	"encoding/binary": true,
	"encoding/csv":    true,
	"encoding/gob":    true,
	"encoding/hex":    true,
	"encoding/json":   true,
	"encoding/xml":    true,
	"errors":          true,
	"fmt":             true,
	"hash":            true,
	"hash/adler32":    true,
	"hash/crc32":      true,
	"hash/crc64":      true,
	"hash/fnv":        true,
	"hash/maphash":    true,
	"html":            true,
	"iter":            true,
	"maps":            true,
	"math":            true,
	"math/big":        true,
	"math/bits":       true,
	"math/cmplx":      true,
	"path":            true,
	"reflect":         true,
	"regexp":          true,
	"slices":          true,
	"sort":            true,
	"strconv":         true,
	"strings":         true,
	"unicode":         true,
	"unicode/utf16":   true,
	"unicode/utf8":    true,
}

func isPureStdlib(pkgPath string) bool {
	return PureStdlibPackages[pkgPath]
}
