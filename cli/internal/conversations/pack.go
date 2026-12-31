package conversations

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"fluttairbar/cli/internal/cliutil"
)

const imageNote = "screenshot left out of this copy"

var (
	base64Bytes   = []byte("base64")
	trimSlashesRe = regexp.MustCompile(`^/+|/+$`)
	extraSafeRe   = regexp.MustCompile(`[^A-Za-z0-9._]`)
)

func alreadyCompressed(p string) bool {
	return compressedExtRe.MatchString(p)
}

func copyName(relative, source string) string {
	if alreadyCompressed(source) {
		return relative
	}
	return relative + ".gz"
}

func extraName(p string) string {
	trimmed := trimSlashesRe.ReplaceAllString(p, "")
	return extraSafeRe.ReplaceAllString(trimmed, "-")
}

// stripImages replaces embedded base64 screenshots/images inside a decoded JSON value
// with a short size note, incrementing *count for each replaced image.
func stripImages(v any, count *int) any {
	switch x := v.(type) {
	case map[string]any:
		typ, _ := x["type"].(string)
		media, _ := x["media_type"].(string)
		if typ == "base64" && strings.HasPrefix(media, "image/") {
			if data, ok := x["data"].(string); ok {
				*count++
				x["data"] = fmt.Sprintf("[%s: %d KB]", imageNote, (len(data)*3/4)/1024)
				return x
			}
		}
		if typ == "input_image" || typ == "image" {
			if url, ok := x["image_url"].(string); ok && strings.HasPrefix(url, "data:image/") {
				*count++
				x["image_url"] = fmt.Sprintf("[%s: %d KB]", imageNote, (len(url)*3/4)/1024)
			}
		}
		for k, val := range x {
			x[k] = stripImages(val, count)
		}
		return x
	case []any:
		for i, item := range x {
			x[i] = stripImages(item, count)
		}
		return x
	default:
		return v
	}
}

func decodeJSONValue(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return nil, err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, errors.New("trailing content")
	}
	return val, nil
}

func encodeJSONNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func slimLine(line []byte, images *int) []byte {
	if !bytes.Contains(line, base64Bytes) {
		return line
	}
	val, err := decodeJSONValue(line)
	if err != nil {
		return line
	}
	before := *images
	slim := stripImages(val, images)
	if *images == before {
		return line
	}
	encoded, err := encodeJSONNoEscape(slim)
	if err != nil {
		return line
	}
	return encoded
}

func sameJSON(a, b any) bool {
	switch x := a.(type) {
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, xv := range x {
			yv, exists := y[k]
			if !exists || !sameJSON(xv, yv) {
				return false
			}
		}
		return true
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !sameJSON(x[i], y[i]) {
				return false
			}
		}
		return true
	case json.Number:
		if y, ok := b.(json.Number); ok {
			if x.String() == y.String() {
				return true
			}
			xf, xerr := x.Float64()
			yf, yerr := y.Float64()
			return xerr == nil && yerr == nil && xf == yf
		}
		return false
	default:
		return a == b
	}
}

func copyRawFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func packFile(source, target string, images *int, drop func(any) bool, dropped *int) error {
	tmp, err := uniqueTempPath(target)
	if err != nil {
		return err
	}
	cleanup := func() { _ = os.Remove(tmp) }

	if alreadyCompressed(source) {
		if err := copyRawFile(source, tmp); err != nil {
			cleanup()
			return err
		}
		if err := os.Rename(tmp, target); err != nil {
			cleanup()
			return err
		}
		return nil
	}

	srcFile, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { _ = srcFile.Close() }()

	dstFile, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	gz, err := gzip.NewWriterLevel(dstFile, 6)
	if err != nil {
		_ = dstFile.Close()
		cleanup()
		return err
	}

	transcript := strings.HasSuffix(source, ".jsonl")
	br := bufio.NewReaderSize(srcFile, 64*1024)
	for {
		rawLine, rerr := br.ReadBytes('\n')
		hasNewline := len(rawLine) > 0 && rawLine[len(rawLine)-1] == '\n'
		line := rawLine
		if hasNewline {
			line = rawLine[:len(rawLine)-1]
		}
		if len(rawLine) > 0 {
			skip := false
			if drop != nil {
				if val, jerr := decodeJSONValue(line); jerr == nil && drop(val) {
					if dropped != nil {
						*dropped++
					}
					skip = true
				}
			}
			if !skip {
				outLine := line
				if transcript {
					outLine = slimLine(line, images)
				}
				if _, werr := gz.Write(outLine); werr != nil {
					_ = gz.Close()
					_ = dstFile.Close()
					cleanup()
					return werr
				}
				if hasNewline {
					if _, werr := gz.Write([]byte{'\n'}); werr != nil {
						_ = gz.Close()
						_ = dstFile.Close()
						cleanup()
						return werr
					}
				}
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			_ = gz.Close()
			_ = dstFile.Close()
			cleanup()
			return rerr
		}
	}
	if err := gz.Close(); err != nil {
		_ = dstFile.Close()
		cleanup()
		return err
	}
	if err := dstFile.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		cleanup()
		return err
	}
	return nil
}

func manifestMatches(entry any, st fileStat) bool {
	list, ok := entry.([]any)
	if !ok || len(list) != 2 {
		return false
	}
	toInt64 := func(v any) (int64, bool) {
		switch n := v.(type) {
		case json.Number:
			i, err := n.Int64()
			return i, err == nil
		case float64:
			return int64(n), true
		case int64:
			return n, true
		case int:
			return int64(n), true
		default:
			return 0, false
		}
	}
	sz, ok1 := toInt64(list[0])
	mt, ok2 := toInt64(list[1])
	return ok1 && ok2 && sz == st.size && mt == st.mtimeMicros
}

func readManifest(p string) map[string]any {
	data, err := os.ReadFile(p)
	if err != nil {
		return map[string]any{}
	}
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil || m == nil {
		return map[string]any{}
	}
	return m
}

func pack(local cliutil.Local, settings *ConversationSettings) (map[string]any, error) {
	folder := filepath.Join(local.Home, filepath.FromSlash(BackupRoot), local.Device)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return nil, err
	}
	left, err := findLeftOut(local, settings.Exclude, folder)
	if err != nil {
		return nil, err
	}
	if err := updateAgyWorkspaces(agyExcludedCachePath(local, folder), left.AgyWorkspaces); err != nil {
		return nil, err
	}
	manifestPath := filepath.Join(folder, manifestName)
	manifest := readManifest(manifestPath)

	failed := []string{}
	packedCount := 0
	unchangedCount := 0
	sessions := 0
	var originalBytes int64
	var copyBytes int64
	images := 0
	dropped := 0

	type packRoot struct {
		root string
		into string
	}
	roots := make([]packRoot, 0, len(historySources)+len(settings.Extras))
	for _, hs := range historySources {
		roots = append(roots, packRoot{
			root: filepath.Join(local.Home, filepath.FromSlash(hs.From)),
			into: hs.To,
		})
	}
	for _, ex := range settings.Extras {
		if ex.Device == local.Device {
			roots = append(roots, packRoot{
				root: ex.Path,
				into: "extra/" + extraName(ex.Path),
			})
		}
	}

	for _, r := range roots {
		if _, err := os.Stat(r.root); err != nil {
			continue
		}
		files, _ := filesBelow(r.root, false)
		for _, source := range files {
			rest := ""
			if source != r.root {
				rest = posixRelative(strings.TrimPrefix(source, r.root+string(filepath.Separator)))
			}
			rel := r.into
			if rest != "" {
				rel = r.into + "/" + rest
			}
			if !isSafeRelative(rest) {
				failed = append(failed, rel+": unsafe relative path")
				continue
			}
			if !includedHistoryFile(r.into, rest) {
				continue
			}
			cname := copyName(rel, source)
			if left.leavesOut(cname) {
				continue
			}
			st, ok := fileState(source)
			if !ok {
				continue
			}
			if strings.HasSuffix(source, ".jsonl") {
				sessions++
			}
			originalBytes += st.size
			target := filepath.Join(folder, filepath.FromSlash(cname))
			filtered := len(settings.Exclude) > 0 && historyFiles[rel]
			_, targetErr := os.Stat(target)
			unchanged := !filtered && manifestMatches(manifest[rel], st) && targetErr == nil
			if unchanged {
				unchangedCount++
			} else {
				var dropFn func(any) bool
				if filtered {
					dropFn = left.dropsLine
				}
				if err := packFile(source, target, &images, dropFn, &dropped); err != nil {
					failed = append(failed, fmt.Sprintf("%s: %s", rel, err.Error()))
				} else {
					manifest[rel] = []int64{st.size, st.mtimeMicros}
					packedCount++
				}
			}
			if info, statErr := os.Stat(target); statErr == nil {
				copyBytes += info.Size()
			}
		}
	}

	manifestJSON, err := json.Marshal(manifest)
	if err != nil {
		return nil, err
	}
	if err := writeTempAtomically(manifestPath, string(manifestJSON)); err != nil {
		return nil, err
	}

	excList := settings.Exclude
	if excList == nil {
		excList = []string{}
	}
	return map[string]any{
		"schema_version":         ConversationsSchema,
		"device":                 local.Device,
		"folder":                 folder,
		"packed":                 packedCount,
		"unchanged":              unchangedCount,
		"failed":                 failed,
		"original_bytes":         originalBytes,
		"copy_bytes":             copyBytes,
		"images_left_out":        images,
		"sessions":               sessions,
		"exclude":                excList,
		"excluded":               left.toJSON(),
		"excluded_paths":         left.sortedPaths(),
		"history_lines_left_out": dropped,
	}, nil
}

// lineIterator mimics Dart's LineSplitter over a streaming reader, handling
// arbitrary line lengths without fixed buffer caps.
type lineIterator struct {
	br  *bufio.Reader
	eof bool
}

func newLineIterator(r io.Reader) *lineIterator {
	return &lineIterator{br: bufio.NewReaderSize(r, 64*1024)}
}

func (it *lineIterator) next() (string, bool, error) {
	if it.eof {
		return "", false, nil
	}
	raw, err := it.br.ReadBytes('\n')
	if err != nil {
		if errors.Is(err, io.EOF) {
			it.eof = true
			if len(raw) == 0 {
				return "", false, nil
			}
			return string(stripLineEnding(raw)), true, nil
		}
		return "", false, err
	}
	return string(stripLineEnding(raw)), true, nil
}

func verifyHistory(local cliutil.Local, settings *ConversationSettings, provider string) (map[string]any, error) {
	folder := filepath.Join(local.Home, filepath.FromSlash(BackupRoot), local.Device)
	left, err := findLeftOut(local, settings.Exclude, folder)
	if err != nil {
		return nil, err
	}
	files := 0
	records := 0
	failed := 0
	skipped := 0
	sessions := 0
	opaque := 0
	errCounts := map[string]int{}
	addErr := func(reason string) {
		errCounts[reason]++
		failed++
	}

	for _, hs := range historySources {
		if !strings.HasPrefix(hs.To, provider+"/") {
			continue
		}
		root := filepath.Join(local.Home, filepath.FromSlash(hs.From))
		paths, err := filesBelow(root, true)
		if err != nil {
			return nil, err
		}
		for _, p := range paths {
			rest := ""
			if p != root {
				rest = posixRelative(strings.TrimPrefix(p, root+string(filepath.Separator)))
			}
			if !isSafeRelative(rest) {
				addErr("unsafe relative path")
				continue
			}
			if !includedHistoryFile(hs.To, rest) || !strings.HasSuffix(p, ".jsonl") {
				continue
			}
			rel := hs.To
			if rest != "" {
				rel = hs.To + "/" + rest
			}
			cname := copyName(rel, p)
			if left.leavesOut(cname) {
				skipped++
				continue
			}
			files++
			isHist := historyFiles[rel]
			reason := verifyOneFile(p, filepath.Join(folder, filepath.FromSlash(cname)), isHist, left)
			if reason != "" {
				addErr(reason)
				continue
			}
			c, op := countVerifiedFile(p, isHist, left)
			records += c
			opaque += op
			if !isHist && c > 0 {
				sessions++
			}
		}
	}

	return map[string]any{
		"schema_version": ConversationsSchema,
		"provider":       provider,
		"files":          files,
		"session_files":  sessions,
		"unparsed_lines": opaque,
		"records":        records,
		"excluded_files": skipped,
		"failed":         failed,
		"errors":         errCounts,
		"ok":             failed == 0 && sessions > 0,
	}, nil
}

func verifyOneFile(srcPath, archivePath string, isHist bool, left *LeftOut) string {
	before, ok := fileState(srcPath)
	if !ok {
		return "missing"
	}
	srcFile, err := os.Open(srcPath)
	if err != nil {
		return "PathAccessException"
	}
	defer func() { _ = srcFile.Close() }()

	archFile, err := os.Open(archivePath)
	if err != nil {
		return "PathNotFoundException"
	}
	defer func() { _ = archFile.Close() }()

	gz, err := gzip.NewReader(archFile)
	if err != nil {
		return "FormatException"
	}
	defer func() { _ = gz.Close() }()

	srcIt := newLineIterator(srcFile)
	archIt := newLineIterator(gz)

	for {
		srcLine, hasSrc, err := srcIt.next()
		if err != nil {
			return "FileSystemException"
		}
		if !hasSrc {
			break
		}
		val, jerr := decodeJSONValue([]byte(srcLine))
		if jerr != nil {
			// Damaged source line must be preserved verbatim.
			archLine, hasArch, aerr := archIt.next()
			if aerr != nil || !hasArch || archLine != srcLine {
				return "FormatException"
			}
			continue
		}
		if isHist && left.dropsLine(val) {
			continue
		}
		archLine, hasArch, aerr := archIt.next()
		if aerr != nil {
			return "FormatException"
		}
		if !hasArch {
			return "short"
		}
		if archLine != srcLine {
			archived, aerr := decodeJSONValue([]byte(archLine))
			if aerr != nil {
				return "FormatException"
			}
			if !sameJSON(val, archived) {
				dummy := 0
				stripped := stripImages(val, &dummy)
				if !sameJSON(stripped, archived) {
					return "changed"
				}
			}
		}
	}
	_, hasExtra, err := archIt.next()
	if err != nil {
		return "FormatException"
	}
	after, okAfter := fileState(srcPath)
	if hasExtra || !okAfter || before != after {
		return "extra or unstable"
	}
	return ""
}

func countVerifiedFile(srcPath string, isHist bool, left *LeftOut) (records, opaque int) {
	f, err := os.Open(srcPath)
	if err != nil {
		return 0, 0
	}
	defer func() { _ = f.Close() }()
	it := newLineIterator(f)
	for {
		line, has, err := it.next()
		if err != nil || !has {
			return records, opaque
		}
		val, jerr := decodeJSONValue([]byte(line))
		if jerr != nil {
			opaque++
			continue
		}
		if isHist && left.dropsLine(val) {
			continue
		}
		records++
	}
}
