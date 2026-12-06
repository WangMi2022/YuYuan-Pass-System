package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/config"
	"github.com/WangMi2022/mit-assets-admin/server/global"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/document/model"
	"github.com/WangMi2022/mit-assets-admin/server/utils/upload"
	"gorm.io/gorm"
)

func TestDocumentOriginalUsesPinnedLocalRoot(t *testing.T) {
	db := documentTestDB(t)
	root := global.MAA_CONFIG.Local.StorePath
	doc, err := Document.Upload(documentTestFile(t, "original document"))
	if err != nil {
		t.Fatal(err)
	}

	global.MAA_CONFIG.System.OssType = "minio"
	global.MAA_CONFIG.Local.StorePath = t.TempDir()
	shadow := filepath.Join(global.MAA_CONFIG.Local.StorePath, doc.FileKey)
	if err := os.WriteFile(shadow, []byte("different file"), 0o600); err != nil {
		t.Fatal(err)
	}
	assertOriginalContents(t, doc.ID, "original document")
	if err := Document.Delete(doc.ID); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(root, doc.FileKey)
	if _, err := os.Stat(original); err != nil {
		t.Fatalf("Delete must defer object cleanup until after database commit: %v", err)
	}
	if processed, err := processFileCleanup(t.Context(), db, time.Now(), removeDocumentObject); err != nil || !processed {
		t.Fatalf("cleanup = %v, %v", processed, err)
	}
	if _, err := os.Stat(original); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("original local file still present: %v", err)
	}
	if got, err := os.ReadFile(shadow); err != nil || string(got) != "different file" {
		t.Fatalf("replacement storage changed: %q, %v", got, err)
	}
}

func TestDocumentUploadDoesNotPersistCredentialBearingURL(t *testing.T) {
	documentTestDB(t)
	global.MAA_CONFIG.Local.Path = "https://fixture-user:fixture-password@storage.example.test?token=fixture-token"
	doc, err := Document.Upload(documentTestFile(t, "original document"))
	if err != nil {
		t.Fatal(err)
	}
	stored, err := Document.Get(doc.ID)
	if err != nil || doc.FileURL != "" || stored.FileURL != "" {
		t.Fatal("credential-bearing public URL was retained in document metadata")
	}
	assertOriginalContents(t, doc.ID, "original document")
}

func TestDocumentOriginalUsesPinnedMinioBucket(t *testing.T) {
	db := documentTestDB(t)
	const bucket = "original-documents"
	const contents = "isolated MinIO original"
	var objectPath atomic.Value
	var deleted atomic.Bool
	original := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Query().Has("location") && strings.TrimSuffix(r.URL.Path, "/") == "/"+bucket {
			_, _ = io.WriteString(w, `<LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/">us-east-1</LocationConstraint>`)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/"+bucket+"/archive/") {
			http.Error(w, "wrong location", http.StatusBadRequest)
			return
		}
		switch r.Method {
		case http.MethodPut:
			_, _ = io.Copy(io.Discard, r.Body)
			objectPath.Store(r.URL.Path)
			w.Header().Set("ETag", `"test-etag"`)
		case http.MethodGet, http.MethodHead:
			if r.URL.Path != objectPath.Load() || deleted.Load() {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Length", fmt.Sprint(len(contents)))
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
			w.Header().Set("ETag", `"test-etag"`)
			if r.Method == http.MethodGet {
				_, _ = io.WriteString(w, contents)
			}
		case http.MethodDelete:
			if r.URL.Path != objectPath.Load() {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			deleted.Store(true)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer original.Close()
	var replacementCalls atomic.Int32
	replacement := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		replacementCalls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer replacement.Close()

	global.MAA_CONFIG.System.OssType = "minio"
	global.MAA_CONFIG.Minio = config.Minio{
		Endpoint: strings.TrimPrefix(original.URL, "http://"), BucketName: bucket, BasePath: "archive",
		BucketUrl: "https://public-documents.example.test", AccessKeyId: "fixture-access-id", AccessKeySecret: "fixture-password",
	}
	doc, err := Document.Upload(documentTestFile(t, contents))
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{global.MAA_CONFIG.Minio.Endpoint, bucket, "fixture-access-id", "fixture-password"} {
		if strings.Contains(string(payload), private) {
			t.Fatalf("serialized document unexpectedly includes %q", private)
		}
	}
	global.MAA_CONFIG.System.OssType = "local"
	global.MAA_CONFIG.Minio.Endpoint = strings.TrimPrefix(replacement.URL, "http://")
	global.MAA_CONFIG.Minio.BucketName = "replacement-documents"
	global.MAA_CONFIG.Minio.UseSSL = true
	assertOriginalContents(t, doc.ID, contents)
	if err := Document.Delete(doc.ID); err != nil {
		t.Fatal(err)
	}
	if processed, err := processFileCleanup(t.Context(), db, time.Now(), removeDocumentObject); err != nil || !processed {
		t.Fatalf("cleanup = %v, %v", processed, err)
	}
	if !deleted.Load() || replacementCalls.Load() != 0 {
		t.Fatalf("deleted original = %v, requests to replacement = %d", deleted.Load(), replacementCalls.Load())
	}
}

func TestLegacyDocumentDeletionRequiresCorroboratedActiveLocation(t *testing.T) {
	for _, tc := range []struct {
		name, kind, active, url string
		wantErr                 error
	}{
		{name: "matching local", kind: "local", active: "local", url: "uploads/legacy.txt"},
		{name: "blank recorded type with matching location", active: "local", url: "uploads/legacy.txt"},
		{name: "different public location", kind: "local", active: "local", url: "old-uploads/legacy.txt", wantErr: errLegacyLocation},
		{name: "missing original URL", kind: "local", active: "local", wantErr: errLegacyLocation},
		{name: "different active driver", kind: "local", active: "minio", url: "uploads/legacy.txt", wantErr: errLegacyLocation},
		{name: "unsupported historical driver", kind: "qiniu", active: "qiniu", url: "https://legacy.example.test/legacy.txt", wantErr: errUnmanagedDocStorage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := documentTestDB(t)
			global.MAA_CONFIG.System.OssType = tc.active
			doc := model.Document{Title: "legacy", OriginalName: "legacy.txt", StorageType: tc.kind, FileKey: "legacy.txt", FileURL: tc.url}
			if err := db.Create(&doc).Error; err != nil {
				t.Fatal(err)
			}
			if err := Document.Delete(doc.ID); !errors.Is(err, tc.wantErr) {
				t.Fatalf("Delete() = %v, want %v", err, tc.wantErr)
			}
			_, getErr := Document.Get(doc.ID)
			var jobs []model.FileCleanupJob
			if err := db.Find(&jobs).Error; err != nil {
				t.Fatal(err)
			}
			if tc.wantErr != nil {
				if getErr != nil || len(jobs) != 0 {
					t.Fatalf("unconfirmed legacy file lost metadata: get = %v, jobs = %d", getErr, len(jobs))
				}
				return
			}
			if !errors.Is(getErr, gorm.ErrRecordNotFound) || len(jobs) != 1 || jobs[0].StorageType != "local" ||
				jobs[0].StorageLocation.StorageRoot != global.MAA_CONFIG.Local.StorePath {
				t.Fatalf("legacy cleanup not pinned: get = %v, jobs = %+v", getErr, jobs)
			}
		})
	}
}

type documentUploadAdapter struct {
	uploadFile func(*multipart.FileHeader) (string, string, error)
	deleteFile func(string) error
}

func (a documentUploadAdapter) UploadFile(file *multipart.FileHeader) (string, string, error) {
	return a.uploadFile(file)
}

func (a documentUploadAdapter) DeleteFile(key string) error { return a.deleteFile(key) }

func TestUnmanagedDocumentStorageKeepsUploadsAndHTTPReads(t *testing.T) {
	db := documentTestDB(t)
	const contents = "remote original"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, contents)
	}))
	defer server.Close()
	global.MAA_CONFIG.System.OssType = "qiniu"
	var uploads, deletes int
	svc := documentService{providerForUpload: func(kind string) upload.OSS {
		if kind != "qiniu" {
			t.Fatalf("selected upload provider %s, want qiniu", kind)
		}
		return documentUploadAdapter{
			uploadFile: func(file *multipart.FileHeader) (string, string, error) {
				uploads++
				if file.Filename != "source.txt" {
					t.Fatalf("provider upload received file %q", file.Filename)
				}
				return server.URL + "/legacy.txt", "legacy.txt", nil
			},
			deleteFile: func(string) error {
				deletes++
				return nil
			},
		}
	}}
	doc, err := svc.Upload(documentTestFile(t, contents))
	if err != nil || uploads != 1 || doc.StorageType != "qiniu" || doc.FileKey != "legacy.txt" {
		t.Fatalf("upload via existing adapter = %+v, calls = %d, error = %v", doc, uploads, err)
	}
	assertOriginalContents(t, doc.ID, contents)
	if err := svc.Delete(doc.ID); !errors.Is(err, errUnmanagedDocStorage) {
		t.Fatalf("Delete() = %v, want explicit unmanaged storage error", err)
	}
	if deletes != 0 {
		t.Fatal("unmanaged adapter was called to delete without a pinned location")
	}
	assertFileCleanupJobCount(t, db, 0)
	assertOriginalContents(t, doc.ID, contents)
}

func assertOriginalContents(t *testing.T, documentID uint, want string) {
	t.Helper()
	_, object, _, err := Document.OpenFile(documentID)
	if err != nil {
		t.Fatal(err)
	}
	defer object.Close()
	if got, err := io.ReadAll(object); err != nil || string(got) != want {
		t.Fatalf("original = %q, error = %v; want %q", got, err, want)
	}
}
