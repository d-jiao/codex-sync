package sync

import (
	"bytes"
	"path"
	"strings"
)

// Windows paths inside synced text.
//
// The remote form is the same for every platform: "${HOME}/proj/file", with
// forward slashes. On macOS and Linux a mapping is a plain byte substitution.
// Windows needs more care, because a backslash is also the escape character of
// the formats the paths are embedded in: C:\Users\bob is C:\\Users\\bob in a
// JSON string and C:\\\\Users\\\\bob in JSON nested inside a JSON string (tool
// call arguments). Substituting the raw path would turn a rollout into invalid
// JSON.
//
//   - Normalizing recognizes the path at any of those escape depths, in either
//     slash style and any letter case, and converts the separators of the rest
//     of the path, so the result is usable on every platform.
//   - Resolving writes C:/Users/bob, which Windows accepts and which is valid
//     at every escape depth. A quoted value that is nothing but a path (a cwd
//     field, a config.toml project key) gets native backslashes, escaped for
//     its format, because Codex compares those as paths.

// contentFormat is how a file escapes backslashes.
type contentFormat int

const (
	formatText contentFormat = iota
	formatJSON
	formatTOML
)

func contentFormatOf(relPath string) contentFormat {
	switch path.Ext(stripConflictSuffix(relPath)) {
	case ".json", ".jsonl":
		return formatJSON
	case ".toml":
		return formatTOML
	}
	return formatText
}

// windowsPath is a mapped local directory on Windows.
type windowsPath struct {
	drive      byte     // letter, any case; 0 for a UNC path, which is only resolved
	components []string // path components below the root
	slashed    string   // C:/Users/bob
}

// parseWindowsPath returns nil when p is not an absolute Windows path. The
// decision depends on the shape of the path, not on the running platform, so
// both directions are testable everywhere.
func parseWindowsPath(p string) *windowsPath {
	slashed := strings.TrimRight(strings.ReplaceAll(p, `\`, "/"), "/")
	switch {
	case strings.HasPrefix(p, `\\`):
		return &windowsPath{slashed: slashed}
	case len(slashed) >= 2 && isASCIILetter(slashed[0]) && slashed[1] == ':' &&
		(len(slashed) == 2 || slashed[2] == '/'):
		w := &windowsPath{drive: slashed[0], slashed: slashed}
		for _, c := range strings.Split(slashed[2:], "/") {
			if c != "" {
				w.components = append(w.components, c)
			}
		}
		return w
	}
	return nil
}

// normalize replaces every occurrence of the path with token.
func (w *windowsPath) normalize(data []byte, token string, format contentFormat) []byte {
	if w.drive == 0 {
		return data
	}
	var out []byte
	copied := 0
	for from := 0; ; {
		i := bytes.IndexByte(data[from:], ':')
		if i < 0 {
			break
		}
		colon := from + i
		from = colon + 1
		start, end, tail, ok := w.matchAt(data, colon, format)
		if !ok || start < copied {
			continue
		}
		out = append(out, data[copied:start]...)
		out = append(out, token...)
		out = append(out, tail...)
		copied, from = end, end
	}
	if copied == 0 {
		return data
	}
	return append(out, data[copied:]...)
}

// matchAt matches the path whose drive colon is at data[colon]. It returns the
// span to replace and the remainder of the path with forward slashes.
func (w *windowsPath) matchAt(data []byte, colon int, format contentFormat) (start, end int, tail []byte, ok bool) {
	start = colon - 1
	if start < 0 || lowerASCII(data[start]) != lowerASCII(w.drive) {
		return 0, 0, nil, false
	}
	if followsWord(data, start) {
		return 0, 0, nil, false
	}

	pos := colon + 1
	// run is the number of backslashes in one separator; 0 means "/".
	run := backslashRun(data, pos)
	switch run {
	case 0:
		if pos >= len(data) || data[pos] != '/' {
			return 0, 0, nil, false
		}
	case 1:
		if format == formatJSON {
			return 0, 0, nil, false // an escape sequence, not a separator
		}
	case 2, 4, 8:
	default:
		return 0, 0, nil, false
	}

	for _, c := range w.components {
		if run == 0 {
			if pos >= len(data) || data[pos] != '/' {
				return 0, 0, nil, false
			}
			pos++
		} else {
			if backslashRun(data, pos) != run {
				return 0, 0, nil, false
			}
			pos += run
		}
		if pos+len(c) > len(data) || !bytes.EqualFold(data[pos:pos+len(c)], []byte(c)) {
			return 0, 0, nil, false
		}
		pos += len(c)
	}
	// C:\Users\merv must not match inside C:\Users\mervyn.
	if pos < len(data) && (isWordByte(data[pos]) || data[pos] == '.' || data[pos] == '-') {
		return 0, 0, nil, false
	}

	// Drop a verbatim prefix (\\?\C:\...): it has no meaning elsewhere.
	if run > 0 {
		sep := strings.Repeat(`\`, run)
		if verbatim := sep + sep + "?" + sep; bytes.HasSuffix(data[:start], []byte(verbatim)) &&
			!followsWord(data, start-len(verbatim)) {
			start -= len(verbatim)
		}
	}

	// A quoted value that is entirely a path may contain spaces.
	if start > 0 && (data[start-1] == '"' || data[start-1] == '\'') {
		if e, t, whole := pathTail(data, pos, run, data[start-1]); whole {
			return start, e, t, true
		}
	}
	end, tail, _ = pathTail(data, pos, run, 0)
	return start, end, tail, true
}

// followsWord reports whether a path starting at pos would be glued to a word:
// "abc:" is not a drive. The n of an escaped newline is not a word.
func followsWord(data []byte, pos int) bool {
	return pos > 0 && isWordByte(data[pos-1]) && (pos < 2 || data[pos-2] != '\\')
}

// pathTail reads the rest of a path from data[pos:], converting separators of
// run backslashes to "/". With a quote it accepts spaces and reports whether the
// path reaches that closing quote; without one it stops at whitespace. A shorter
// run of backslashes belongs to an escape sequence of the surrounding format and
// ends the path, so escapes are never split.
func pathTail(data []byte, pos, run int, quote byte) (end int, tail []byte, whole bool) {
	for pos < len(data) {
		c := data[pos]
		if c == '\\' {
			n := backslashRun(data, pos)
			if run == 0 || n < run {
				whole = quote != 0 && pos+n < len(data) && data[pos+n] == quote
				return pos, tail, whole
			}
			tail = append(tail, '/')
			pos += run
			continue
		}
		if quote != 0 && c == quote {
			return pos, tail, true
		}
		if isPathDelimiter(c) || (quote == 0 && (c == ' ' || c == '\'' || c == '`')) {
			break
		}
		tail = append(tail, c)
		pos++
	}
	return pos, tail, false
}

// resolve replaces every token with the path.
func (w *windowsPath) resolve(data []byte, token string, format contentFormat) []byte {
	tok := []byte(token)
	var out []byte
	copied := 0
	for {
		i := bytes.Index(data[copied:], tok)
		if i < 0 {
			break
		}
		start := copied + i
		end := start + len(tok)
		out = append(out, data[copied:start]...)
		if sep, closing := w.nativeValue(data, start, end, format); sep != "" {
			value := w.slashed + string(data[end:closing])
			out = append(out, strings.ReplaceAll(value, "/", sep)...)
			end = closing
		} else {
			out = append(out, w.slashed...)
		}
		copied = end
	}
	if copied == 0 {
		return data
	}
	return append(out, data[copied:]...)
}

// nativeValue reports whether the token at data[start:end] begins a quoted
// value that is entirely a path. It returns the backslash separator as that
// quoting style spells it and the position of the closing quote, or "".
func (w *windowsPath) nativeValue(data []byte, start, end int, format contentFormat) (sep string, closing int) {
	if format == formatText || start == 0 {
		return "", 0
	}
	quote := data[start-1]
	switch {
	case quote == '"' && (start < 2 || data[start-2] != '\\'):
		sep = `\\`
	case quote == '\'' && format == formatTOML:
		sep = `\`
	default:
		return "", 0
	}
	if end < len(data) && data[end] != '/' && data[end] != quote {
		return "", 0
	}
	for pos := end; pos < len(data); pos++ {
		c := data[pos]
		if c == quote {
			return sep, pos
		}
		if c == '\\' || isPathDelimiter(c) {
			break
		}
	}
	return "", 0
}

// isPathDelimiter reports bytes that cannot occur in a Windows file name.
func isPathDelimiter(c byte) bool {
	return c < 0x20 || strings.IndexByte(`"<>|:*?`, c) >= 0
}

func backslashRun(data []byte, pos int) int {
	n := 0
	for pos+n < len(data) && data[pos+n] == '\\' {
		n++
	}
	return n
}

func isASCIILetter(c byte) bool { return lowerASCII(c) >= 'a' && lowerASCII(c) <= 'z' }

func lowerASCII(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

// isWordByte includes every non-ASCII byte: user names are not always ASCII.
func isWordByte(c byte) bool {
	return isASCIILetter(c) || (c >= '0' && c <= '9') || c == '_' || c >= 0x80
}
