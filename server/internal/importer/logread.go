package importer

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"io"
	"strings"

	"github.com/chordpli/tmula/server/internal/domain"
)

// maxLine bounds one line of a log, so that a file without line breaks cannot
// fill the memory. It is also how much of a file can be looked at before reading
// it, which is what tells a log from an API description.
const maxLine = 1 << 20

// notText are files people pick by mistake, known by their first bytes. Naming
// what is wrong helps more than "format not recognized".
var notText = []struct {
	magic string
	is    error
}{
	{"PK\x03\x04", domain.Tell("the file is a zip archive; unpack it first", "zip 파일이에요. 먼저 풀어 주세요")},
	{"\x28\xb5\x2f\xfd", domain.Tell("the file is compressed with zstd; unpack it first", "zstd로 압축한 파일이에요. 먼저 풀어 주세요")},
	{"\xfd7zXZ\x00", domain.Tell("the file is compressed with xz; unpack it first", "xz로 압축한 파일이에요. 먼저 풀어 주세요")},
	{"BZh", domain.Tell("the file is compressed with bzip2; unpack it first", "bzip2로 압축한 파일이에요. 먼저 풀어 주세요")},
	{"\xff\xfe", domain.Tell("the file is UTF-16 text, which PowerShell's > writes; save it as UTF-8", "UTF-16 텍스트예요. PowerShell에서 >로 저장하면 이렇게 돼요. UTF-8로 저장해 주세요")},
	{"\xfe\xff", domain.Tell("the file is UTF-16 text; save it as UTF-8", "UTF-16 텍스트예요. UTF-8로 저장해 주세요")},
}

// Open prepares a file for reading: it undoes gzip, which log rotation applies,
// and drops the byte order mark some Windows tools write. The first MiB of what is
// left can be peeked at.
func Open(r io.Reader) (*bufio.Reader, error) {
	in := bufio.NewReaderSize(r, maxLine)
	// A read error is not lost here: the reader reports it again on the next read.
	head, _ := in.Peek(8)
	for _, f := range notText {
		if bytes.HasPrefix(head, []byte(f.magic)) {
			return nil, f.is
		}
	}
	if bytes.HasPrefix(head, []byte("\x1f\x8b")) {
		unzipped, err := gzip.NewReader(in)
		if err == nil {
			in = bufio.NewReaderSize(unzipped, maxLine)
			if head, err = in.Peek(8); len(head) > 0 || err == io.EOF {
				err = nil // what is wrong further on comes up when reading on
			}
		}
		if err != nil {
			return nil, domain.Tell("the file looks like gzip but cannot be unpacked", "gzip 파일 같은데 풀 수 없어요")
		}
	}
	if bytes.HasPrefix(head, []byte("\xef\xbb\xbf")) {
		_, _ = in.Discard(3) // these bytes are in the buffer already
	}
	return in, nil
}

// nextLine returns the next line without its line break. A line longer than
// maxLine is skipped; cut says so, and only its beginning is returned.
func nextLine(in *bufio.Reader) (line []byte, cut bool, err error) {
	line, err = in.ReadSlice('\n')
	if err == bufio.ErrBufferFull {
		line, cut = bytes.Clone(line[:1024]), true
		for err == bufio.ErrBufferFull {
			_, err = in.ReadSlice('\n')
		}
	}
	return bytes.TrimRight(line, "\r\n"), cut, err
}

// LooksLikeAccessLog reports whether data, the beginning of a file, holds lines
// of a supported access-log format. It exists for format auto-detection: no line
// of an OpenAPI or HAR document parses as a log record.
func LooksLikeAccessLog(data []byte) bool {
	_, ok := DetectAccessLogFormat(data)
	return ok
}

// DetectAccessLogFormat tells which supported format the lines of data are in,
// returning one of the Format* constants. The format of most lines wins: a log can
// begin with anything, from a line that rotation cut in half to the start-up
// messages of the other services in a docker compose log.
func DetectAccessLogFormat(data []byte) (string, bool) {
	votes := map[string]int{}
	best := ""
	for line := range bytes.Lines(data) {
		format, ok := detectLineFormat(strings.TrimSpace(string(line)))
		if !ok {
			continue
		}
		votes[format]++
		if votes[format] > votes[best] {
			best = format
		}
	}
	return best, best != ""
}

// detectLineFormat classifies a single line.
func detectLineFormat(line string) (string, bool) {
	if strings.HasPrefix(line, "#Version") || strings.HasPrefix(line, "#Fields") {
		return FormatCloudFront, true
	}
	if _, err := (albParser{}).parse(line); err == nil {
		return FormatALB, true
	}
	if _, err := (textParser{}).parse(line); err == nil {
		return FormatCombined, true
	}
	if _, err := newJSONParser().parse(line); err != nil {
		return "", false
	}
	// These parse alike; telling them apart lets the stats name the producer.
	switch {
	case strings.Contains(line, `"RequestMethod"`):
		return FormatTraefik, true
	case strings.Contains(line, `"http.log.access`), strings.Contains(line, `"request":{`) && strings.Contains(line, `"uri":`):
		return FormatCaddy, true
	}
	return FormatJSONLines, true
}
