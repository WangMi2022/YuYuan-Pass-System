package service

import (
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/config"
	"github.com/WangMi2022/mit-assets-admin/server/global"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/document/model"
	"github.com/WangMi2022/mit-assets-admin/server/utils/upload"
	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

var (
	errDocumentLocation    = errors.New("文档原文件存储位置缺失或无效")
	errLegacyLocation      = errors.New("无法确认文档原文件的旧存储位置，请恢复上传时的存储配置后再删除")
	errUnmanagedDocStorage = errors.New("此存储类型暂不支持自动清理原文件，文档记录已保留")
	errDocumentUpload      = errors.New("文档原文件保存失败")
)

func validDocumentLocation(kind string, location model.DocumentStorageLocation) bool {
	switch kind {
	case "local":
		return filepath.IsAbs(location.StorageRoot)
	case "minio":
		// MinIO expects host[:port], not a URL or a credential-bearing endpoint.
		return location.StorageEndpoint != "" && location.StorageBucket != "" &&
			!strings.ContainsAny(location.StorageEndpoint, " /\\?#@\t\r\n")
	default:
		return false
	}
}

func activeDocumentStorage(cfg config.Server) string {
	if kind := strings.TrimSpace(cfg.System.OssType); kind != "" {
		return kind
	}
	return "local"
}

func configuredDocumentLocation(cfg config.Server, kind string) (model.DocumentStorageLocation, string, error) {
	var location model.DocumentStorageLocation
	switch kind {
	case "local":
		if strings.TrimSpace(cfg.Local.StorePath) == "" {
			return location, "", errDocumentLocation
		}
		root, err := filepath.Abs(cfg.Local.StorePath)
		if err != nil {
			return location, "", errDocumentLocation
		}
		location.StorageRoot = root
		return location, cfg.Local.Path, nil
	case "minio":
		location.StorageEndpoint = strings.TrimSpace(cfg.Minio.Endpoint)
		location.StorageBucket = strings.TrimSpace(cfg.Minio.BucketName)
		location.StorageUseSSL = cfg.Minio.UseSSL
		if !validDocumentLocation(kind, location) {
			return model.DocumentStorageLocation{}, "", errDocumentLocation
		}
		return location, cfg.Minio.BucketUrl, nil
	default:
		return location, "", errUnmanagedDocStorage
	}
}

func safeDocumentPublicURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		(u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	return raw
}

// Only corroborated legacy records may use the current location for deletion. Legacy
// reads remain compatible, but no cleanup job ever resolves against a mutable location.
func pinDocumentCleanupLocation(doc *model.Document, cfg config.Server) error {
	kind := strings.TrimSpace(doc.StorageType)
	if kind != "" && kind != "local" && kind != "minio" {
		return errUnmanagedDocStorage
	}
	if doc.StorageLocation != (model.DocumentStorageLocation{}) {
		if !validDocumentLocation(kind, doc.StorageLocation) {
			return errDocumentLocation
		}
		doc.StorageType = kind
		return nil
	}
	active := activeDocumentStorage(cfg)
	if kind != "" && kind != active {
		return errLegacyLocation
	}
	location, base, err := configuredDocumentLocation(cfg, active)
	if err != nil || strings.TrimSpace(base) == "" || doc.FileURL == "" || safeDocumentPublicURL(base+"/"+doc.FileKey) != doc.FileURL {
		return errLegacyLocation
	}
	doc.StorageType, doc.StorageLocation = active, location
	return nil
}

func documentMinioClient(location model.DocumentStorageLocation, cfg config.Minio) (*minio.Client, error) {
	if !validDocumentLocation("minio", location) {
		return nil, errDocumentLocation
	}
	// The shared upload client caches its first endpoint and bucket. Use the pinned
	// location here, with credentials read at runtime rather than persisted.
	return minio.New(location.StorageEndpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.AccessKeyId, cfg.AccessKeySecret, ""),
		Secure: location.StorageUseSSL,
	})
}

func (s *documentService) uploadDocumentObject(cfg config.Server, kind string, file *multipart.FileHeader, ext string) (model.DocumentStorageLocation, string, string, error) {
	if kind == "local" || kind == "minio" {
		location, base, err := configuredDocumentLocation(cfg, kind)
		if err != nil {
			return location, "", "", err
		}
		key, err := storeDocumentObject(file, kind, location, cfg.Minio, ext)
		if err != nil {
			return location, "", "", errDocumentUpload
		}
		return location, safeDocumentPublicURL(base + "/" + key), key, nil
	}

	var location model.DocumentStorageLocation
	provider := s.unmanagedUploadAdapter(kind)
	if provider == nil {
		return location, "", "", errors.New("未知的文档原文件存储类型")
	}
	fileURL, key, err := provider.UploadFile(file)
	if err != nil {
		return location, "", "", errDocumentUpload
	}
	return location, safeDocumentPublicURL(fileURL), key, nil
}

// These existing adapters still read mutable global config. They remain usable for
// upload, but lack a pinned-location deletion interface and must not run in cleanup.
func (s *documentService) unmanagedUploadAdapter(kind string) upload.OSS {
	if s.providerForUpload != nil {
		return s.providerForUpload(kind)
	}
	switch kind {
	case "qiniu":
		return &upload.Qiniu{}
	case "tencent-cos":
		return &upload.TencentCOS{}
	case "aliyun-oss":
		return &upload.AliyunOSS{}
	case "huawei-obs":
		return upload.HuaWeiObs
	case "aws-s3":
		return &upload.AwsS3{}
	case "cloudflare-r2":
		return &upload.CloudflareR2{}
	default:
		return nil
	}
}

func storeDocumentObject(file *multipart.FileHeader, kind string, location model.DocumentStorageLocation, cfg config.Minio, ext string) (string, error) {
	input, err := file.Open()
	if err != nil {
		return "", err
	}
	defer input.Close()
	key := uuid.NewString() + ext
	switch kind {
	case "local":
		if err = os.MkdirAll(location.StorageRoot, 0o755); err != nil {
			return "", err
		}
		root, err := os.OpenRoot(location.StorageRoot)
		if err != nil {
			return "", err
		}
		defer root.Close()
		output, err := root.OpenFile(key, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return "", err
		}
		_, copyErr := io.Copy(output, input)
		if err = errors.Join(copyErr, output.Close()); err != nil {
			_ = root.Remove(key)
			return "", err
		}
		return key, nil
	case "minio":
		client, err := documentMinioClient(location, cfg)
		if err != nil {
			return "", err
		}
		prefix := cfg.BasePath
		if prefix == "" {
			prefix = "uploads"
		}
		key = prefix + "/" + time.Now().Format("2006-01-02") + "/" + key
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		bucket := location.StorageBucket
		options := minio.PutObjectOptions{ContentType: documentContentType(ext, file.Header.Get("Content-Type"))}
		_, err = client.PutObject(ctx, bucket, key, input, file.Size, options)
		if minio.ToErrorResponse(err).Code == "NoSuchBucket" {
			// Preserve first-upload bucket initialization without creating buckets on reads/deletes.
			if createErr := client.MakeBucket(ctx, bucket, minio.MakeBucketOptions{}); createErr != nil &&
				minio.ToErrorResponse(createErr).Code != "BucketAlreadyOwnedByYou" {
				return "", createErr
			}
			if _, seekErr := input.Seek(0, io.SeekStart); seekErr != nil {
				return "", seekErr
			}
			_, err = client.PutObject(ctx, bucket, key, input, file.Size, options)
		}
		return key, err
	default:
		return "", errDocumentLocation
	}
}

func openDocumentObject(ctx context.Context, doc model.Document, cfg config.Server) (io.ReadCloser, error) {
	kind, location := doc.StorageType, doc.StorageLocation
	if location == (model.DocumentStorageLocation{}) {
		var err error
		location, _, err = configuredDocumentLocation(cfg, kind)
		if err != nil {
			return nil, err
		}
	}
	switch kind {
	case "local":
		if !filepath.IsAbs(location.StorageRoot) {
			return nil, errDocumentLocation
		}
		key := strings.TrimLeft(strings.ReplaceAll(doc.FileKey, "\\", "/"), "/")
		return os.OpenInRoot(location.StorageRoot, key)
	case "minio":
		client, err := documentMinioClient(location, cfg.Minio)
		if err != nil {
			return nil, err
		}
		object, err := client.GetObject(ctx, location.StorageBucket, doc.FileKey, minio.GetObjectOptions{})
		if err != nil {
			return nil, err
		}
		if _, err = object.Stat(); err != nil {
			_ = object.Close()
			return nil, err
		}
		return object, nil
	default:
		return nil, errDocumentLocation
	}
}

func removeDocumentObject(ctx context.Context, job model.FileCleanupJob) error {
	switch job.StorageType {
	case "local":
		if !filepath.IsAbs(job.StorageLocation.StorageRoot) || !filepath.IsLocal(job.FileKey) || job.FileKey == "." {
			return errDocumentLocation
		}
		root, err := os.OpenRoot(job.StorageLocation.StorageRoot)
		if err != nil {
			return err // The original root may be temporarily offline.
		}
		defer root.Close()
		info, err := root.Lstat(job.FileKey)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("文档原文件不是普通文件")
		}
		if err = root.Remove(job.FileKey); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	case "minio":
		client, err := documentMinioClient(job.StorageLocation, global.MAA_CONFIG.Minio)
		if err != nil {
			return err
		}
		err = client.RemoveObject(ctx, job.StorageLocation.StorageBucket, job.FileKey, minio.RemoveObjectOptions{})
		if minio.ToErrorResponse(err).Code == "NoSuchKey" {
			return nil
		}
		return err
	default:
		return errDocumentLocation
	}
}
