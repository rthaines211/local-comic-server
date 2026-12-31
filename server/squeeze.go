package server

import (
	"compress/gzip"
	"net/http"
	"strings"
	"sync"
)

// squeezeFrom is the size from which text is worth squeezing: below it an answer
// fits in one packet anyway.
const squeezeFrom = 1024

var gzips = sync.Pool{New: func() any {
	gz, _ := gzip.NewWriterLevel(nil, 5) // 0.05 s for the first sync of 10,000 comics
	return gz
}}

// squeeze sends text (JSON, XML, HTML) as gzip to who takes it, which every HTTP
// library asks for by itself. A library's first sync is a tenth of the size
// then. Pictures and comics are squeezed already and go as they are.
func squeeze(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead || !takesGzip(r) {
			next.ServeHTTP(w, r)
			return
		}
		sw := &squeezer{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		sw.finish()
	})
}

func takesGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		name, q, _ := strings.Cut(strings.ReplaceAll(part, " ", ""), ";")
		if strings.EqualFold(name, "gzip") {
			return strings.Trim(strings.TrimPrefix(q, "q="), "0.") != "" || q == ""
		}
	}
	return false
}

// squeezer holds back the start of an answer until it is clear whether it is
// squeezed.
type squeezer struct {
	http.ResponseWriter
	status  int
	start   []byte
	gz      *gzip.Writer
	decided bool
}

func (s *squeezer) WriteHeader(code int) {
	if s.decided || code < 200 {
		s.ResponseWriter.WriteHeader(code)
		return
	}
	if s.status == 0 {
		s.status = code
	}
	if code == http.StatusNoContent || code == http.StatusNotModified || !s.isText() {
		s.decide(false)
	}
}

// isText goes by the headers. Without a type it is up to the first bytes.
func (s *squeezer) isText() bool {
	h := s.Header()
	if h.Get("Content-Encoding") != "" || h.Get("Content-Range") != "" || h.Get("ETag") != "" {
		return false
	}
	typ, _, _ := strings.Cut(h.Get("Content-Type"), ";")
	typ = strings.TrimSpace(typ)
	return typ == "" || typ != "text/event-stream" && (strings.HasPrefix(typ, "text/") ||
		typ == "application/json" || typ == "application/xml" || strings.HasSuffix(typ, "+xml") || strings.HasSuffix(typ, "+json") ||
		strings.HasSuffix(typ, "javascript"))
}

func (s *squeezer) Write(b []byte) (int, error) {
	if !s.decided {
		if s.status == 0 {
			s.status = http.StatusOK
		}
		if !s.isText() {
			s.decide(false)
		} else if len(s.start)+len(b) < squeezeFrom {
			s.start = append(s.start, b...)
			return len(b), nil
		} else {
			if s.Header().Get("Content-Type") == "" {
				// As net/http does, which would only see the squeezed bytes.
				s.Header().Set("Content-Type", http.DetectContentType(append(s.start, b...)))
			}
			s.decide(s.isText())
		}
	}
	if s.gz != nil {
		return s.gz.Write(b)
	}
	return s.ResponseWriter.Write(b)
}

// decide sends the headers and what was held back.
func (s *squeezer) decide(gz bool) {
	s.decided = true
	if s.isText() {
		s.Header().Add("Vary", "Accept-Encoding")
	}
	if gz {
		s.Header().Del("Content-Length")
		s.Header().Set("Content-Encoding", "gzip")
		s.gz = gzips.Get().(*gzip.Writer)
		s.gz.Reset(s.ResponseWriter)
	}
	if s.status != 0 {
		s.ResponseWriter.WriteHeader(s.status)
	}
	if len(s.start) == 0 {
		return
	}
	if gz {
		s.gz.Write(s.start)
	} else {
		s.ResponseWriter.Write(s.start)
	}
	s.start = nil
}

func (s *squeezer) finish() {
	if !s.decided {
		s.decide(false)
	}
	if s.gz != nil {
		s.gz.Close()
		s.gz.Reset(nil)
		gzips.Put(s.gz)
	}
}

// Flush sends what there is now. An answer that is flushed before it is long
// enough to squeeze is one that comes in small parts, and goes as it is.
func (s *squeezer) Flush() {
	if !s.decided {
		s.decide(false)
	}
	if s.gz != nil {
		s.gz.Flush()
	}
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the connection.
func (s *squeezer) Unwrap() http.ResponseWriter { return s.ResponseWriter }
