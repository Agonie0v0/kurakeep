package storage

import (
	"fmt"

	"google.golang.org/protobuf/encoding/protowire"
)

type wireMarshaler interface {
	marshalWire() []byte
}

type wireUnmarshaler interface {
	unmarshalWire([]byte) error
}

// wireCodec implements grpc/encoding.Codec using lightweight protowire serialization.
type wireCodec struct{}

func (wireCodec) Name() string {
	return "proto"
}

func (wireCodec) Marshal(v any) ([]byte, error) {
	m, ok := v.(wireMarshaler)
	if !ok {
		return nil, fmt.Errorf("wireCodec: type %T does not implement wireMarshaler", v)
	}
	return m.marshalWire(), nil
}

func (wireCodec) Unmarshal(data []byte, v any) error {
	u, ok := v.(wireUnmarshaler)
	if !ok {
		return fmt.Errorf("wireCodec: type %T does not implement wireUnmarshaler", v)
	}
	return u.unmarshalWire(data)
}

type cd2Timestamp struct {
	Seconds int64
	Nanos   int32
}

func (t cd2Timestamp) marshalWire() []byte {
	var b []byte
	if t.Seconds != 0 {
		b = protowire.AppendTag(b, 1, protowire.VarintType)
		b = protowire.AppendVarint(b, uint64(t.Seconds))
	}
	if t.Nanos != 0 {
		b = protowire.AppendTag(b, 2, protowire.VarintType)
		b = protowire.AppendVarint(b, uint64(t.Nanos))
	}
	return b
}

func (t *cd2Timestamp) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]

		switch num {
		case 1:
			if typ != protowire.VarintType {
				n = protowire.ConsumeFieldValue(num, typ, b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				continue
			}
			v, n := protowire.ConsumeVarint(b)
			if n < 0 {
				return protowire.ParseError(n)
			}
			b = b[n:]
			t.Seconds = int64(v)
		case 2:
			if typ != protowire.VarintType {
				n = protowire.ConsumeFieldValue(num, typ, b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				continue
			}
			v, n := protowire.ConsumeVarint(b)
			if n < 0 {
				return protowire.ParseError(n)
			}
			b = b[n:]
			t.Nanos = int32(v)
		default:
			n = protowire.ConsumeFieldValue(num, typ, b)
			if n < 0 {
				return protowire.ParseError(n)
			}
			b = b[n:]
		}
	}
	return nil
}

type cd2File struct {
	ID           string
	Name         string
	FullPathName string
	Size         int64
	WriteTime    *cd2Timestamp
	IsDirectory  bool
}

func (f cd2File) marshalWire() []byte {
	var b []byte
	if f.ID != "" {
		b = protowire.AppendTag(b, 1, protowire.BytesType)
		b = protowire.AppendString(b, f.ID)
	}
	if f.Name != "" {
		b = protowire.AppendTag(b, 2, protowire.BytesType)
		b = protowire.AppendString(b, f.Name)
	}
	if f.FullPathName != "" {
		b = protowire.AppendTag(b, 3, protowire.BytesType)
		b = protowire.AppendString(b, f.FullPathName)
	}
	if f.Size != 0 {
		b = protowire.AppendTag(b, 4, protowire.VarintType)
		b = protowire.AppendVarint(b, uint64(f.Size))
	}
	if f.WriteTime != nil {
		sub := f.WriteTime.marshalWire()
		b = protowire.AppendTag(b, 7, protowire.BytesType)
		b = protowire.AppendBytes(b, sub)
	}
	if f.IsDirectory {
		b = protowire.AppendTag(b, 30, protowire.VarintType)
		b = protowire.AppendVarint(b, 1)
	}
	return b
}

func (f *cd2File) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]

		switch num {
		case 1:
			if typ != protowire.BytesType {
				if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				continue
			}
			v, n := protowire.ConsumeString(b)
			if n < 0 {
				return protowire.ParseError(n)
			}
			b = b[n:]
			f.ID = v
		case 2:
			if typ != protowire.BytesType {
				if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				continue
			}
			v, n := protowire.ConsumeString(b)
			if n < 0 {
				return protowire.ParseError(n)
			}
			b = b[n:]
			f.Name = v
		case 3:
			if typ != protowire.BytesType {
				if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				continue
			}
			v, n := protowire.ConsumeString(b)
			if n < 0 {
				return protowire.ParseError(n)
			}
			b = b[n:]
			f.FullPathName = v
		case 4:
			if typ != protowire.VarintType {
				if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				continue
			}
			v, n := protowire.ConsumeVarint(b)
			if n < 0 {
				return protowire.ParseError(n)
			}
			b = b[n:]
			f.Size = int64(v)
		case 7:
			if typ != protowire.BytesType {
				if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				continue
			}
			sub, n := protowire.ConsumeBytes(b)
			if n < 0 {
				return protowire.ParseError(n)
			}
			b = b[n:]
			if f.WriteTime == nil {
				f.WriteTime = &cd2Timestamp{}
			}
			if err := f.WriteTime.unmarshalWire(sub); err != nil {
				return err
			}
		case 30:
			if typ != protowire.VarintType {
				if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				continue
			}
			v, n := protowire.ConsumeVarint(b)
			if n < 0 {
				return protowire.ParseError(n)
			}
			b = b[n:]
			f.IsDirectory = v != 0
		default:
			if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
				return protowire.ParseError(n)
			}
			b = b[n:]
		}
	}
	return nil
}

type listSubFileRequest struct {
	Path         string
	ForceRefresh bool
	CheckExpires bool
}

func (r listSubFileRequest) marshalWire() []byte {
	var b []byte
	if r.Path != "" {
		b = protowire.AppendTag(b, 1, protowire.BytesType)
		b = protowire.AppendString(b, r.Path)
	}
	if r.ForceRefresh {
		b = protowire.AppendTag(b, 2, protowire.VarintType)
		b = protowire.AppendVarint(b, 1)
	}
	if r.CheckExpires {
		b = protowire.AppendTag(b, 3, protowire.VarintType)
		b = protowire.AppendVarint(b, 1)
	}
	return b
}

func (r *listSubFileRequest) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]

		switch num {
		case 1:
			if typ == protowire.BytesType {
				v, n := protowire.ConsumeString(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.Path = v
				continue
			}
		case 2:
			if typ == protowire.VarintType {
				v, n := protowire.ConsumeVarint(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.ForceRefresh = v != 0
				continue
			}
		case 3:
			if typ == protowire.VarintType {
				v, n := protowire.ConsumeVarint(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.CheckExpires = v != 0
				continue
			}
		}
		if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
	}
	return nil
}

type subFilesReply struct {
	SubFiles []cd2File
}

func (r subFilesReply) marshalWire() []byte {
	var b []byte
	for _, f := range r.SubFiles {
		sub := f.marshalWire()
		b = protowire.AppendTag(b, 1, protowire.BytesType)
		b = protowire.AppendBytes(b, sub)
	}
	return b
}

func (r *subFilesReply) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]

		if num == 1 && typ == protowire.BytesType {
			sub, n := protowire.ConsumeBytes(b)
			if n < 0 {
				return protowire.ParseError(n)
			}
			b = b[n:]
			var f cd2File
			if err := f.unmarshalWire(sub); err != nil {
				return err
			}
			r.SubFiles = append(r.SubFiles, f)
			continue
		}
		if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
	}
	return nil
}

type createFolderRequest struct {
	ParentPath string
	FolderName string
}

func (r createFolderRequest) marshalWire() []byte {
	var b []byte
	if r.ParentPath != "" {
		b = protowire.AppendTag(b, 1, protowire.BytesType)
		b = protowire.AppendString(b, r.ParentPath)
	}
	if r.FolderName != "" {
		b = protowire.AppendTag(b, 2, protowire.BytesType)
		b = protowire.AppendString(b, r.FolderName)
	}
	return b
}

func (r *createFolderRequest) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]

		switch num {
		case 1:
			if typ == protowire.BytesType {
				v, n := protowire.ConsumeString(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.ParentPath = v
				continue
			}
		case 2:
			if typ == protowire.BytesType {
				v, n := protowire.ConsumeString(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.FolderName = v
				continue
			}
		}
		if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
	}
	return nil
}

type createFolderResult struct {
	FolderCreated *cd2File
	Result        *fileOperationResult
}

func (r createFolderResult) marshalWire() []byte {
	var b []byte
	if r.FolderCreated != nil {
		sub := r.FolderCreated.marshalWire()
		b = protowire.AppendTag(b, 1, protowire.BytesType)
		b = protowire.AppendBytes(b, sub)
	}
	if r.Result != nil {
		sub := r.Result.marshalWire()
		b = protowire.AppendTag(b, 2, protowire.BytesType)
		b = protowire.AppendBytes(b, sub)
	}
	return b
}

func (r *createFolderResult) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]

		switch num {
		case 1:
			if typ == protowire.BytesType {
				sub, n := protowire.ConsumeBytes(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				if r.FolderCreated == nil {
					r.FolderCreated = &cd2File{}
				}
				if err := r.FolderCreated.unmarshalWire(sub); err != nil {
					return err
				}
				continue
			}
		case 2:
			if typ == protowire.BytesType {
				sub, n := protowire.ConsumeBytes(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				if r.Result == nil {
					r.Result = &fileOperationResult{}
				}
				if err := r.Result.unmarshalWire(sub); err != nil {
					return err
				}
				continue
			}
		}
		if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
	}
	return nil
}

type renameFileRequest struct {
	TheFilePath string
	NewName     string
}

func (r renameFileRequest) marshalWire() []byte {
	var b []byte
	if r.TheFilePath != "" {
		b = protowire.AppendTag(b, 1, protowire.BytesType)
		b = protowire.AppendString(b, r.TheFilePath)
	}
	if r.NewName != "" {
		b = protowire.AppendTag(b, 2, protowire.BytesType)
		b = protowire.AppendString(b, r.NewName)
	}
	return b
}

func (r *renameFileRequest) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]

		switch num {
		case 1:
			if typ == protowire.BytesType {
				v, n := protowire.ConsumeString(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.TheFilePath = v
				continue
			}
		case 2:
			if typ == protowire.BytesType {
				v, n := protowire.ConsumeString(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.NewName = v
				continue
			}
		}
		if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
	}
	return nil
}

type moveFileRequest struct {
	TheFilePaths   []string
	DestPath       string
	ConflictPolicy int32
}

func (r moveFileRequest) marshalWire() []byte {
	var b []byte
	for _, p := range r.TheFilePaths {
		b = protowire.AppendTag(b, 1, protowire.BytesType)
		b = protowire.AppendString(b, p)
	}
	if r.DestPath != "" {
		b = protowire.AppendTag(b, 2, protowire.BytesType)
		b = protowire.AppendString(b, r.DestPath)
	}
	if r.ConflictPolicy != 0 {
		b = protowire.AppendTag(b, 3, protowire.VarintType)
		b = protowire.AppendVarint(b, uint64(r.ConflictPolicy))
	}
	return b
}

func (r *moveFileRequest) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]

		switch num {
		case 1:
			if typ == protowire.BytesType {
				v, n := protowire.ConsumeString(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.TheFilePaths = append(r.TheFilePaths, v)
				continue
			}
		case 2:
			if typ == protowire.BytesType {
				v, n := protowire.ConsumeString(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.DestPath = v
				continue
			}
		case 3:
			if typ == protowire.VarintType {
				v, n := protowire.ConsumeVarint(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.ConflictPolicy = int32(v)
				continue
			}
		}
		if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
	}
	return nil
}

type multiFileRequest struct {
	Paths []string
}

func (r multiFileRequest) marshalWire() []byte {
	var b []byte
	for _, p := range r.Paths {
		b = protowire.AppendTag(b, 1, protowire.BytesType)
		b = protowire.AppendString(b, p)
	}
	return b
}

func (r *multiFileRequest) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]

		if num == 1 && typ == protowire.BytesType {
			v, n := protowire.ConsumeString(b)
			if n < 0 {
				return protowire.ParseError(n)
			}
			b = b[n:]
			r.Paths = append(r.Paths, v)
			continue
		}
		if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
	}
	return nil
}

type fileOperationResult struct {
	Success         bool
	ErrorMessage    string
	ResultFilePaths []string
}

func (r fileOperationResult) marshalWire() []byte {
	var b []byte
	if r.Success {
		b = protowire.AppendTag(b, 1, protowire.VarintType)
		b = protowire.AppendVarint(b, 1)
	}
	if r.ErrorMessage != "" {
		b = protowire.AppendTag(b, 2, protowire.BytesType)
		b = protowire.AppendString(b, r.ErrorMessage)
	}
	for _, p := range r.ResultFilePaths {
		b = protowire.AppendTag(b, 3, protowire.BytesType)
		b = protowire.AppendString(b, p)
	}
	return b
}

func (r *fileOperationResult) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]

		switch num {
		case 1:
			if typ == protowire.VarintType {
				v, n := protowire.ConsumeVarint(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.Success = v != 0
				continue
			}
		case 2:
			if typ == protowire.BytesType {
				v, n := protowire.ConsumeString(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.ErrorMessage = v
				continue
			}
		case 3:
			if typ == protowire.BytesType {
				v, n := protowire.ConsumeString(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.ResultFilePaths = append(r.ResultFilePaths, v)
				continue
			}
		}
		if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
	}
	return nil
}

type getDownloadUrlPathRequest struct {
	Path         string
	Preview      bool
	LazyRead     bool
	GetDirectURL bool
}

func (r getDownloadUrlPathRequest) marshalWire() []byte {
	var b []byte
	if r.Path != "" {
		b = protowire.AppendTag(b, 1, protowire.BytesType)
		b = protowire.AppendString(b, r.Path)
	}
	if r.Preview {
		b = protowire.AppendTag(b, 2, protowire.VarintType)
		b = protowire.AppendVarint(b, 1)
	}
	if r.LazyRead {
		b = protowire.AppendTag(b, 3, protowire.VarintType)
		b = protowire.AppendVarint(b, 1)
	}
	if r.GetDirectURL {
		b = protowire.AppendTag(b, 4, protowire.VarintType)
		b = protowire.AppendVarint(b, 1)
	}
	return b
}

func (r *getDownloadUrlPathRequest) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]

		switch num {
		case 1:
			if typ == protowire.BytesType {
				v, n := protowire.ConsumeString(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.Path = v
				continue
			}
		case 2:
			if typ == protowire.VarintType {
				v, n := protowire.ConsumeVarint(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.Preview = v != 0
				continue
			}
		case 3:
			if typ == protowire.VarintType {
				v, n := protowire.ConsumeVarint(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.LazyRead = v != 0
				continue
			}
		case 4:
			if typ == protowire.VarintType {
				v, n := protowire.ConsumeVarint(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.GetDirectURL = v != 0
				continue
			}
		}
		if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
	}
	return nil
}

type downloadUrlPathInfo struct {
	DownloadURLPath   string
	ExpiresIn         uint64
	DirectURL         string
	UserAgent         string
	AdditionalHeaders map[string]string
}

func (r downloadUrlPathInfo) marshalWire() []byte {
	var b []byte
	if r.DownloadURLPath != "" {
		b = protowire.AppendTag(b, 1, protowire.BytesType)
		b = protowire.AppendString(b, r.DownloadURLPath)
	}
	if r.ExpiresIn != 0 {
		b = protowire.AppendTag(b, 2, protowire.VarintType)
		b = protowire.AppendVarint(b, r.ExpiresIn)
	}
	if r.DirectURL != "" {
		b = protowire.AppendTag(b, 3, protowire.BytesType)
		b = protowire.AppendString(b, r.DirectURL)
	}
	if r.UserAgent != "" {
		b = protowire.AppendTag(b, 4, protowire.BytesType)
		b = protowire.AppendString(b, r.UserAgent)
	}
	for k, v := range r.AdditionalHeaders {
		var entry []byte
		if k != "" {
			entry = protowire.AppendTag(entry, 1, protowire.BytesType)
			entry = protowire.AppendString(entry, k)
		}
		if v != "" {
			entry = protowire.AppendTag(entry, 2, protowire.BytesType)
			entry = protowire.AppendString(entry, v)
		}
		b = protowire.AppendTag(b, 5, protowire.BytesType)
		b = protowire.AppendBytes(b, entry)
	}
	return b
}

func (r *downloadUrlPathInfo) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]

		switch num {
		case 1:
			if typ == protowire.BytesType {
				v, n := protowire.ConsumeString(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.DownloadURLPath = v
				continue
			}
		case 2:
			if typ == protowire.VarintType {
				v, n := protowire.ConsumeVarint(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.ExpiresIn = v
				continue
			}
		case 3:
			if typ == protowire.BytesType {
				v, n := protowire.ConsumeString(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.DirectURL = v
				continue
			}
		case 4:
			if typ == protowire.BytesType {
				v, n := protowire.ConsumeString(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.UserAgent = v
				continue
			}
		case 5:
			if typ == protowire.BytesType {
				sub, n := protowire.ConsumeBytes(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				k, v, err := unmarshalStringPair(sub)
				if err != nil {
					return err
				}
				if k != "" {
					if r.AdditionalHeaders == nil {
						r.AdditionalHeaders = make(map[string]string)
					}
					r.AdditionalHeaders[k] = v
				}
				continue
			}
		}
		if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
	}
	return nil
}

func unmarshalStringPair(b []byte) (string, string, error) {
	var k, v string
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return "", "", protowire.ParseError(n)
		}
		b = b[n:]
		switch num {
		case 1:
			if typ == protowire.BytesType {
				s, n := protowire.ConsumeString(b)
				if n < 0 {
					return "", "", protowire.ParseError(n)
				}
				b = b[n:]
				k = s
				continue
			}
		case 2:
			if typ == protowire.BytesType {
				s, n := protowire.ConsumeString(b)
				if n < 0 {
					return "", "", protowire.ParseError(n)
				}
				b = b[n:]
				v = s
				continue
			}
		}
		if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
			return "", "", protowire.ParseError(n)
		}
		b = b[n:]
	}
	return k, v, nil
}

type createFileRequest struct {
	ParentPath string
	FileName   string
}

func (r createFileRequest) marshalWire() []byte {
	var b []byte
	if r.ParentPath != "" {
		b = protowire.AppendTag(b, 1, protowire.BytesType)
		b = protowire.AppendString(b, r.ParentPath)
	}
	if r.FileName != "" {
		b = protowire.AppendTag(b, 2, protowire.BytesType)
		b = protowire.AppendString(b, r.FileName)
	}
	return b
}

func (r *createFileRequest) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		switch num {
		case 1:
			if typ == protowire.BytesType {
				v, n := protowire.ConsumeString(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.ParentPath = v
				continue
			}
		case 2:
			if typ == protowire.BytesType {
				v, n := protowire.ConsumeString(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.FileName = v
				continue
			}
		}
		if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
	}
	return nil
}

type createFileResult struct {
	FileHandle uint64
}

func (r createFileResult) marshalWire() []byte {
	var b []byte
	if r.FileHandle != 0 {
		b = protowire.AppendTag(b, 1, protowire.VarintType)
		b = protowire.AppendVarint(b, r.FileHandle)
	}
	return b
}

func (r *createFileResult) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		if num == 1 && typ == protowire.VarintType {
			v, n := protowire.ConsumeVarint(b)
			if n < 0 {
				return protowire.ParseError(n)
			}
			b = b[n:]
			r.FileHandle = v
			continue
		}
		if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
	}
	return nil
}

type writeFileRequest struct {
	FileHandle        uint64
	StartPos          uint64
	Length            uint64
	Buffer            []byte
	CloseFile         bool
	UploadImmediately bool
}

func (r writeFileRequest) marshalWire() []byte {
	var b []byte
	if r.FileHandle != 0 {
		b = protowire.AppendTag(b, 1, protowire.VarintType)
		b = protowire.AppendVarint(b, r.FileHandle)
	}
	if r.StartPos != 0 {
		b = protowire.AppendTag(b, 2, protowire.VarintType)
		b = protowire.AppendVarint(b, r.StartPos)
	}
	if r.Length != 0 {
		b = protowire.AppendTag(b, 3, protowire.VarintType)
		b = protowire.AppendVarint(b, r.Length)
	}
	if len(r.Buffer) > 0 {
		b = protowire.AppendTag(b, 4, protowire.BytesType)
		b = protowire.AppendBytes(b, r.Buffer)
	}
	if r.CloseFile {
		b = protowire.AppendTag(b, 5, protowire.VarintType)
		b = protowire.AppendVarint(b, 1)
	}
	if r.UploadImmediately {
		b = protowire.AppendTag(b, 6, protowire.VarintType)
		b = protowire.AppendVarint(b, 1)
	}
	return b
}

func (r *writeFileRequest) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		switch num {
		case 1:
			if typ == protowire.VarintType {
				v, n := protowire.ConsumeVarint(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.FileHandle = v
				continue
			}
		case 2:
			if typ == protowire.VarintType {
				v, n := protowire.ConsumeVarint(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.StartPos = v
				continue
			}
		case 3:
			if typ == protowire.VarintType {
				v, n := protowire.ConsumeVarint(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.Length = v
				continue
			}
		case 4:
			if typ == protowire.BytesType {
				v, n := protowire.ConsumeBytes(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.Buffer = append([]byte(nil), v...)
				continue
			}
		case 5:
			if typ == protowire.VarintType {
				v, n := protowire.ConsumeVarint(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.CloseFile = v != 0
				continue
			}
		case 6:
			if typ == protowire.VarintType {
				v, n := protowire.ConsumeVarint(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.UploadImmediately = v != 0
				continue
			}
		}
		if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
	}
	return nil
}

type writeFileResult struct {
	BytesWritten uint64
}

func (r writeFileResult) marshalWire() []byte {
	var b []byte
	if r.BytesWritten != 0 {
		b = protowire.AppendTag(b, 1, protowire.VarintType)
		b = protowire.AppendVarint(b, r.BytesWritten)
	}
	return b
}

func (r *writeFileResult) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		if num == 1 && typ == protowire.VarintType {
			v, n := protowire.ConsumeVarint(b)
			if n < 0 {
				return protowire.ParseError(n)
			}
			b = b[n:]
			r.BytesWritten = v
			continue
		}
		if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
	}
	return nil
}

type closeFileRequest struct {
	FileHandle        uint64
	UploadImmediately bool
}

func (r closeFileRequest) marshalWire() []byte {
	var b []byte
	if r.FileHandle != 0 {
		b = protowire.AppendTag(b, 1, protowire.VarintType)
		b = protowire.AppendVarint(b, r.FileHandle)
	}
	if r.UploadImmediately {
		b = protowire.AppendTag(b, 2, protowire.VarintType)
		b = protowire.AppendVarint(b, 1)
	}
	return b
}

func (r *closeFileRequest) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		switch num {
		case 1:
			if typ == protowire.VarintType {
				v, n := protowire.ConsumeVarint(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.FileHandle = v
				continue
			}
		case 2:
			if typ == protowire.VarintType {
				v, n := protowire.ConsumeVarint(b)
				if n < 0 {
					return protowire.ParseError(n)
				}
				b = b[n:]
				r.UploadImmediately = v != 0
				continue
			}
		}
		if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
	}
	return nil
}
