// Command s3server is a small in-memory S3-compatible server used by the end-to-end tests.
//
// It implements the subset of the S3 API that BackupPilot uses, with path-style addressing:
//
//	PUT    /{bucket}                                   create bucket
//	PUT    /{bucket}/{key}                             PutObject
//	GET    /{bucket}/{key}  HEAD /{bucket}/{key}       GetObject / HeadObject
//	DELETE /{bucket}/{key}                             DeleteObject (idempotent)
//	GET    /{bucket}?list-type=2&prefix=…              ListObjectsV2
//	GET|PUT|DELETE /{bucket}?lifecycle                 bucket lifecycle configuration
//	POST   /{bucket}/{key}?uploads                     CreateMultipartUpload
//	PUT    /{bucket}/{key}?partNumber=N&uploadId=…     UploadPart
//	POST   /{bucket}/{key}?uploadId=…                  CompleteMultipartUpload
//	DELETE /{bucket}/{key}?uploadId=…                  AbortMultipartUpload
//
// Requests signed with AWS SigV4 must use the configured access key (the signature itself
// is not verified: this is a test fixture, not a security boundary). Unsigned requests
// are allowed so tests can inspect the bucket with plain HTTP.
//
// Environment: S3_ADDR (default ":9000"), S3_ACCESS_KEY (default "testkey"),
// S3_BUCKETS (comma-separated buckets created at start).
package main

import (
	"bufio"
	"crypto/md5"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type object struct {
	data        []byte
	etag        string
	contentType string
	modified    time.Time
}

type upload struct {
	bucket, key, contentType string
	parts                    map[int][]byte
}

type server struct {
	accessKey string

	mu        sync.Mutex
	buckets   map[string]map[string]*object
	lifecycle map[string][]byte
	uploads   map[string]*upload
	nextID    int
}

func main() {
	s := &server{
		accessKey: env("S3_ACCESS_KEY", "testkey"),
		buckets:   map[string]map[string]*object{},
		lifecycle: map[string][]byte{},
		uploads:   map[string]*upload{},
	}
	for _, b := range strings.Split(os.Getenv("S3_BUCKETS"), ",") {
		if b = strings.TrimSpace(b); b != "" {
			s.buckets[b] = map[string]*object{}
		}
	}
	addr := env("S3_ADDR", ":9000")
	log.Printf("s3server listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, s))
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

type s3Error struct {
	XMLName  xml.Name `xml:"Error"`
	Code     string   `xml:"Code"`
	Message  string   `xml:"Message"`
	Resource string   `xml:"Resource,omitempty"`
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_ = xml.NewEncoder(w).Encode(s3Error{Code: code, Message: msg})
}

func writeXML(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/xml")
	_, _ = io.WriteString(w, xml.Header)
	_ = xml.NewEncoder(w).Encode(v)
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	log.Printf("%s %s", r.Method, r.URL.RequestURI())
	if auth := r.Header.Get("Authorization"); auth != "" {
		if ak := accessKeyOf(auth); ak != s.accessKey {
			writeErr(w, http.StatusForbidden, "InvalidAccessKeyId", "The AWS Access Key Id you provided does not exist in our records.")
			return
		}
	}
	path := strings.TrimPrefix(r.URL.Path, "/")
	bucket, key, _ := strings.Cut(path, "/")
	if bucket == "" {
		writeErr(w, http.StatusBadRequest, "InvalidRequest", "path-style bucket required")
		return
	}
	q := r.URL.Query()

	if key == "" {
		s.bucketOp(w, r, bucket, q)
		return
	}
	if !s.bucketExists(bucket) {
		writeErr(w, http.StatusNotFound, "NoSuchBucket", "The specified bucket does not exist")
		return
	}
	switch {
	case r.Method == http.MethodPost && q.Has("uploads"):
		s.createUpload(w, r, bucket, key)
	case r.Method == http.MethodPut && q.Has("uploadId"):
		s.uploadPart(w, r, q)
	case r.Method == http.MethodPost && q.Has("uploadId"):
		s.completeUpload(w, r, q)
	case r.Method == http.MethodDelete && q.Has("uploadId"):
		s.mu.Lock()
		delete(s.uploads, q.Get("uploadId"))
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPut:
		s.putObject(w, r, bucket, key)
	case r.Method == http.MethodGet || r.Method == http.MethodHead:
		s.getObject(w, r, bucket, key)
	case r.Method == http.MethodDelete:
		s.mu.Lock()
		delete(s.buckets[bucket], key)
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "MethodNotAllowed", r.Method+" is not supported")
	}
}

// accessKeyOf extracts the access key from "AWS4-HMAC-SHA256 Credential=AK/date/region/s3/aws4_request, …".
func accessKeyOf(auth string) string {
	_, rest, ok := strings.Cut(auth, "Credential=")
	if !ok {
		return ""
	}
	ak, _, _ := strings.Cut(rest, "/")
	return ak
}

func (s *server) bucketExists(b string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.buckets[b]
	return ok
}

func (s *server) bucketOp(w http.ResponseWriter, r *http.Request, bucket string, q map[string][]string) {
	_, lifecycle := q["lifecycle"]
	if r.Method == http.MethodPut && !lifecycle {
		s.mu.Lock()
		if _, ok := s.buckets[bucket]; !ok {
			s.buckets[bucket] = map[string]*object{}
		}
		s.mu.Unlock()
		w.WriteHeader(http.StatusOK)
		return
	}
	if !s.bucketExists(bucket) {
		writeErr(w, http.StatusNotFound, "NoSuchBucket", "The specified bucket does not exist")
		return
	}
	switch {
	case lifecycle && r.Method == http.MethodGet:
		s.mu.Lock()
		lc, ok := s.lifecycle[bucket]
		s.mu.Unlock()
		if !ok {
			writeErr(w, http.StatusNotFound, "NoSuchLifecycleConfiguration", "The lifecycle configuration does not exist")
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		_, _ = w.Write(lc)
	case lifecycle && r.Method == http.MethodPut:
		body, err := readBody(r)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "IncompleteBody", err.Error())
			return
		}
		var probe struct {
			Rules []struct {
				ID string `xml:"ID"`
			} `xml:"Rule"`
		}
		if err := xml.Unmarshal(body, &probe); err != nil || len(probe.Rules) == 0 {
			writeErr(w, http.StatusBadRequest, "MalformedXML", "The XML you provided was not well-formed or did not validate")
			return
		}
		s.mu.Lock()
		s.lifecycle[bucket] = body
		s.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	case lifecycle && r.Method == http.MethodDelete:
		s.mu.Lock()
		delete(s.lifecycle, bucket)
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet:
		s.list(w, bucket, r.URL.Query().Get("prefix"))
	case r.Method == http.MethodHead:
		w.WriteHeader(http.StatusOK)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "MethodNotAllowed", r.Method+" is not supported on a bucket")
	}
}

type listResult struct {
	XMLName  xml.Name `xml:"ListBucketResult"`
	Name     string   `xml:"Name"`
	Prefix   string   `xml:"Prefix"`
	KeyCount int      `xml:"KeyCount"`
	Contents []struct {
		Key          string `xml:"Key"`
		LastModified string `xml:"LastModified"`
		ETag         string `xml:"ETag"`
		Size         int    `xml:"Size"`
		StorageClass string `xml:"StorageClass"`
	} `xml:"Contents"`
	IsTruncated bool `xml:"IsTruncated"`
}

func (s *server) list(w http.ResponseWriter, bucket, prefix string) {
	s.mu.Lock()
	res := listResult{Name: bucket, Prefix: prefix}
	keys := make([]string, 0)
	for k := range s.buckets[bucket] {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		o := s.buckets[bucket][k]
		res.Contents = append(res.Contents, struct {
			Key          string `xml:"Key"`
			LastModified string `xml:"LastModified"`
			ETag         string `xml:"ETag"`
			Size         int    `xml:"Size"`
			StorageClass string `xml:"StorageClass"`
		}{k, o.modified.UTC().Format(time.RFC3339), o.etag, len(o.data), "STANDARD"})
	}
	s.mu.Unlock()
	res.KeyCount = len(res.Contents)
	writeXML(w, res)
}

func (s *server) putObject(w http.ResponseWriter, r *http.Request, bucket, key string) {
	body, err := readBody(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "IncompleteBody", err.Error())
		return
	}
	o := &object{data: body, etag: etag(body), contentType: r.Header.Get("Content-Type"), modified: time.Now()}
	s.mu.Lock()
	s.buckets[bucket][key] = o
	s.mu.Unlock()
	w.Header().Set("ETag", o.etag)
	w.WriteHeader(http.StatusOK)
}

func (s *server) getObject(w http.ResponseWriter, r *http.Request, bucket, key string) {
	s.mu.Lock()
	o, ok := s.buckets[bucket][key]
	s.mu.Unlock()
	if !ok {
		writeErr(w, http.StatusNotFound, "NoSuchKey", "The specified key does not exist.")
		return
	}
	ct := o.contentType
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("ETag", o.etag)
	w.Header().Set("Last-Modified", o.modified.UTC().Format(http.TimeFormat))
	w.Header().Set("Content-Length", strconv.Itoa(len(o.data)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(o.data)
	}
}

func (s *server) createUpload(w http.ResponseWriter, r *http.Request, bucket, key string) {
	s.mu.Lock()
	s.nextID++
	id := fmt.Sprintf("upload-%d-%d", time.Now().UnixNano(), s.nextID)
	s.uploads[id] = &upload{bucket: bucket, key: key, contentType: r.Header.Get("Content-Type"), parts: map[int][]byte{}}
	s.mu.Unlock()
	writeXML(w, struct {
		XMLName  xml.Name `xml:"InitiateMultipartUploadResult"`
		Bucket   string   `xml:"Bucket"`
		Key      string   `xml:"Key"`
		UploadID string   `xml:"UploadId"`
	}{Bucket: bucket, Key: key, UploadID: id})
}

func (s *server) uploadPart(w http.ResponseWriter, r *http.Request, q map[string][]string) {
	n, err := strconv.Atoi(first(q["partNumber"]))
	if err != nil || n < 1 || n > 10000 {
		writeErr(w, http.StatusBadRequest, "InvalidArgument", "Part number must be an integer between 1 and 10000")
		return
	}
	body, err := readBody(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "IncompleteBody", err.Error())
		return
	}
	s.mu.Lock()
	u, ok := s.uploads[first(q["uploadId"])]
	if ok {
		u.parts[n] = body
	}
	s.mu.Unlock()
	if !ok {
		writeErr(w, http.StatusNotFound, "NoSuchUpload", "The specified upload does not exist")
		return
	}
	w.Header().Set("ETag", etag(body))
	w.WriteHeader(http.StatusOK)
}

func (s *server) completeUpload(w http.ResponseWriter, r *http.Request, q map[string][]string) {
	var req struct {
		Parts []struct {
			PartNumber int `xml:"PartNumber"`
		} `xml:"Part"`
	}
	body, err := readBody(r)
	if err == nil {
		err = xml.Unmarshal(body, &req)
	}
	if err != nil || len(req.Parts) == 0 {
		writeErr(w, http.StatusBadRequest, "MalformedXML", "The XML you provided was not well-formed or did not validate")
		return
	}
	id := first(q["uploadId"])
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.uploads[id]
	if !ok {
		writeErr(w, http.StatusNotFound, "NoSuchUpload", "The specified upload does not exist")
		return
	}
	var data []byte
	prev := 0
	for _, p := range req.Parts {
		part, ok := u.parts[p.PartNumber]
		if !ok || p.PartNumber <= prev {
			writeErr(w, http.StatusBadRequest, "InvalidPart", "One or more of the specified parts could not be found or are out of order")
			return
		}
		prev = p.PartNumber
		data = append(data, part...)
	}
	sum := md5.Sum(data)
	tag := fmt.Sprintf("%q", hex.EncodeToString(sum[:])+"-"+strconv.Itoa(len(req.Parts)))
	s.buckets[u.bucket][u.key] = &object{data: data, etag: tag, contentType: u.contentType, modified: time.Now()}
	delete(s.uploads, id)
	writeXML(w, struct {
		XMLName xml.Name `xml:"CompleteMultipartUploadResult"`
		Bucket  string   `xml:"Bucket"`
		Key     string   `xml:"Key"`
		ETag    string   `xml:"ETag"`
	}{Bucket: u.bucket, Key: u.key, ETag: tag})
}

func first(v []string) string {
	if len(v) == 0 {
		return ""
	}
	return v[0]
}

func etag(b []byte) string {
	sum := md5.Sum(b)
	return fmt.Sprintf("%q", hex.EncodeToString(sum[:]))
}

// readBody returns the request payload, decoding aws-chunked streaming bodies
// (x-amz-content-sha256: STREAMING-…), which SDKs use for streamed uploads.
func readBody(r *http.Request) ([]byte, error) {
	if !strings.HasPrefix(r.Header.Get("X-Amz-Content-Sha256"), "STREAMING-") {
		return io.ReadAll(r.Body)
	}
	br := bufio.NewReader(r.Body)
	var out []byte
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("aws-chunked: %w", err)
		}
		sizeHex, _, _ := strings.Cut(strings.TrimSpace(line), ";")
		size, err := strconv.ParseInt(sizeHex, 16, 64)
		if err != nil || size < 0 {
			return nil, errors.New("aws-chunked: bad chunk size")
		}
		if size == 0 {
			return out, nil // trailing headers (checksums) are ignored
		}
		chunk := make([]byte, size)
		if _, err := io.ReadFull(br, chunk); err != nil {
			return nil, fmt.Errorf("aws-chunked: %w", err)
		}
		out = append(out, chunk...)
		if _, err := br.Discard(2); err != nil { // CRLF after chunk data
			return nil, fmt.Errorf("aws-chunked: %w", err)
		}
	}
}
