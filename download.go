package filestorage

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/lovego/errs"
)

// DownloadURL make the url for file download
// hosts support specified download url host
func (b *Bucket) DownloadURL(linkObject interface{}, fileHash string, hosts ...string) string {
	if fileHash == "" || !IsHash(fileHash) {
		return fileHash
	}
	q := url.Values{}
	q.Set("b", b.Name)   // bucket
	q.Set("f", fileHash) // file
	if linkObject != nil {
		q.Set("o", fmt.Sprint(linkObject)) // link object
	}
	if len(hosts) > 0 && hosts[0] != "" {
		u, _ := url.Parse(b.DownloadURLPrefix)
		u.Host = hosts[0]
		return u.String() + "?" + q.Encode()
	}
	return b.DownloadURLPrefix + "?" + q.Encode()
}

// DownloadURLs make the urls for files download
// hosts support specified download url host
func (b *Bucket) DownloadURLs(linkObject interface{}, fileHashes []string, hosts ...string) []string {
	urls := make([]string, len(fileHashes))
	for i, hash := range fileHashes {
		urls[i] = b.DownloadURL(linkObject, hash, hosts...)
	}
	return urls
}

// Download file according to the requested bucket, file, link object
func Download(req *http.Request, resp http.ResponseWriter) error {
	q := req.URL.Query()
	bucket, err := GetBucket(q.Get("b"))
	if err != nil {
		return err
	}
	return bucket.Download(nil, resp, q.Get("f"), q.Get("o"))
}

/*
Download file, if object is not empty, the file must be linked to it, otherwise an error is returned.
If RedirectPathPrefix is not empty, an location like following is required in nginx virtual server config.
	location /fs/ {
	  internal;
	  alias /data/file-storage;
	}
The location prefix and alias path should be set according to RedirectPathPrefix and Dir.
*/
func (b *Bucket) Download(db DB, resp http.ResponseWriter, file string, object string) error {
	if err := CheckHash(file); err != nil {
		resp.WriteHeader(http.StatusBadRequest)
		return err
	}
	if object != "" {
		if err := b.EnsureLinked(db, object, file); err != nil {
			resp.WriteHeader(http.StatusBadRequest)
			return err
		}
	}
	filename := filepath.Join(b.Dir, b.FilePath(file))
	checkSetReadPerm(filename)
	if err := b.writeHeader(db, resp, file); err != nil {
		return err
	}
	if b.RedirectPathPrefix != "" {
		resp.Header().Set("X-Accel-Redirect", path.Join(b.RedirectPathPrefix, b.FilePath(file)))
		return nil
	}

	f, err := os.Open(filename)
	if err != nil {
		if os.IsNotExist(err) {
			resp.WriteHeader(http.StatusNotFound)
			return nil
		}
		return err
	}
	defer f.Close()

	_, err = io.Copy(resp, f)
	return err
}

func (b *Bucket) writeHeader(db DB, resp http.ResponseWriter, file string) error {
	row := b.getDB(db).QueryRow(
		fmt.Sprintf(`SELECT type, tranformations, created_at FROM %s WHERE hash = %s`, b.FilesTable, quote(file)),
	)
	var (
		contentType         string
		tranformationsBytes []byte
		createdAtBytes      []byte
	)
	if err := row.Scan(&contentType, &tranformationsBytes, &createdAtBytes); err != nil && err != sql.ErrNoRows {
		return err
	}
	if contentType != "" {
		resp.Header().Set("Content-Type", contentType)
		createdAt, err := time.Parse(timeFormat, string(createdAtBytes))
		if err != nil || createdAt.IsZero() {
			createdAt = time.Now()
		}
		resp.Header().Set("Expires", createdAt.AddDate(10, 0, 0).Format(http.TimeFormat))
		var tranformations = make(map[string]string)
		json.Unmarshal(tranformationsBytes, &tranformations)
		if tranformations["name"] != "" {
			resp.Header().Set("Content-Disposition", "attachment;filename="+tranformations["name"])
		}
	}
	return nil
}

var errInvalidHash = errs.New("args-err", "invalid file hash")

// CheckHash checks if hashes is in file hash format(43 urlsafe base64 characters).
func CheckHash(hashes ...string) error {
	for _, hash := range hashes {
		if !IsHash(hash) {
			return errInvalidHash
		}
	}
	return nil
}

var hashRegexp = regexp.MustCompile(`^[\w-]{43}$`)

// IsHash returns if string s is in file hash format(43 urlsafe base64 characters).
func IsHash(s string) bool {
	return hashRegexp.MatchString(s)
}

// check file read perm
// when no read perm, file can not read, nginx return 403
func checkSetReadPerm(filename string) {
	stat, err := os.Stat(filename)
	if err != nil {
		return
	}
	if strconv.FormatUint(uint64(stat.Mode()), 8) == "644" {
		return
	}
	os.Chmod(filename, 0644)
}
