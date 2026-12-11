package storage

import (
	"fmt"
	"sort"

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

type cd2FileDetailProperties struct {
	TotalFileCount   int64
	TotalFolderCount int64
	TotalSize        int64
	IsFaved          bool
	IsShared         bool
	OriginalPath     string
}

func (p cd2FileDetailProperties) marshalWire() []byte {
	var b []byte
	b = appendWireVarint(b, 1, uint64(p.TotalFileCount))
	b = appendWireVarint(b, 2, uint64(p.TotalFolderCount))
	b = appendWireVarint(b, 3, uint64(p.TotalSize))
	b = appendWireBool(b, 4, p.IsFaved)
	b = appendWireBool(b, 5, p.IsShared)
	b = appendWireString(b, 6, p.OriginalPath)
	return b
}

func (p *cd2FileDetailProperties) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		var err error
		switch {
		case num == 1 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			p.TotalFileCount = int64(v)
		case num == 2 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			p.TotalFolderCount = int64(v)
		case num == 3 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			p.TotalSize = int64(v)
		case num == 4 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			p.IsFaved = v != 0
		case num == 5 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			p.IsShared = v != 0
		case num == 6 && typ == protowire.BytesType:
			p.OriginalPath, b, err = consumeWireString(b)
		default:
			b, err = skipWireField(num, typ, b)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type cd2File struct {
	ID                               string
	Name                             string
	FullPathName                     string
	Size                             int64
	FileType                         int32
	CreateTime                       *cd2Timestamp
	WriteTime                        *cd2Timestamp
	AccessTime                       *cd2Timestamp
	CloudAPI                         *cd2CloudAPI
	OriginalPath                     string
	IsDirectory                      bool
	IsRoot                           bool
	IsCloudRoot                      bool
	IsCloudDirectory                 bool
	IsCloudFile                      bool
	IsSearchResult                   bool
	IsForbidden                      bool
	IsLocal                          bool
	CanSearch                        bool
	HasDetailProperties              bool
	DetailProperties                 *cd2FileDetailProperties
	CanOfflineDownload               bool
	CanAddShareLink                  bool
	CanDeletePermanently             bool
	FileHashes                       map[uint32]string
	CanSyncFileChangesFromCloud      bool
	SupportOfflineDownloadManagement bool
	CanContentSearch                 bool
	ReadOnly                         bool
}

func (f cd2File) marshalWire() []byte {
	var b []byte
	b = appendWireString(b, 1, f.ID)
	b = appendWireString(b, 2, f.Name)
	b = appendWireString(b, 3, f.FullPathName)
	if f.Size != 0 {
		b = appendWireVarint(b, 4, uint64(f.Size))
	}
	if f.FileType != 0 {
		b = appendWireVarint(b, 5, uint64(f.FileType))
	}
	if f.CreateTime != nil {
		b = protowire.AppendTag(b, 6, protowire.BytesType)
		b = protowire.AppendBytes(b, f.CreateTime.marshalWire())
	}
	if f.WriteTime != nil {
		b = protowire.AppendTag(b, 7, protowire.BytesType)
		b = protowire.AppendBytes(b, f.WriteTime.marshalWire())
	}
	if f.AccessTime != nil {
		b = protowire.AppendTag(b, 8, protowire.BytesType)
		b = protowire.AppendBytes(b, f.AccessTime.marshalWire())
	}
	if f.CloudAPI != nil {
		b = protowire.AppendTag(b, 9, protowire.BytesType)
		b = protowire.AppendBytes(b, f.CloudAPI.marshalWire())
	}
	b = appendWireString(b, 14, f.OriginalPath)
	b = appendWireBool(b, 30, f.IsDirectory)
	b = appendWireBool(b, 31, f.IsRoot)
	b = appendWireBool(b, 32, f.IsCloudRoot)
	b = appendWireBool(b, 33, f.IsCloudDirectory)
	b = appendWireBool(b, 34, f.IsCloudFile)
	b = appendWireBool(b, 35, f.IsSearchResult)
	b = appendWireBool(b, 36, f.IsForbidden)
	b = appendWireBool(b, 37, f.IsLocal)
	b = appendWireBool(b, 63, f.CanSearch)
	b = appendWireBool(b, 64, f.HasDetailProperties)
	if f.DetailProperties != nil {
		b = protowire.AppendTag(b, 65, protowire.BytesType)
		b = protowire.AppendBytes(b, f.DetailProperties.marshalWire())
	}
	b = appendWireBool(b, 66, f.CanOfflineDownload)
	b = appendWireBool(b, 67, f.CanAddShareLink)
	b = appendWireBool(b, 69, f.CanDeletePermanently)
	if len(f.FileHashes) > 0 {
		keys := make([]uint32, 0, len(f.FileHashes))
		for k := range f.FileHashes {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
		for _, k := range keys {
			var entry []byte
			entry = protowire.AppendTag(entry, 1, protowire.VarintType)
			entry = protowire.AppendVarint(entry, uint64(k))
			entry = protowire.AppendTag(entry, 2, protowire.BytesType)
			entry = protowire.AppendString(entry, f.FileHashes[k])
			b = protowire.AppendTag(b, 70, protowire.BytesType)
			b = protowire.AppendBytes(b, entry)
		}
	}
	b = appendWireBool(b, 74, f.CanSyncFileChangesFromCloud)
	b = appendWireBool(b, 75, f.SupportOfflineDownloadManagement)
	b = appendWireBool(b, 79, f.CanContentSearch)
	b = appendWireBool(b, 80, f.ReadOnly)
	return b
}

func (f *cd2File) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		var err error
		switch {
		case num == 1 && typ == protowire.BytesType:
			f.ID, b, err = consumeWireString(b)
		case num == 2 && typ == protowire.BytesType:
			f.Name, b, err = consumeWireString(b)
		case num == 3 && typ == protowire.BytesType:
			f.FullPathName, b, err = consumeWireString(b)
		case num == 4 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			f.Size = int64(v)
		case num == 5 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			f.FileType = int32(v)
		case num == 6 && typ == protowire.BytesType:
			var sub []byte
			sub, b, err = consumeWireBytes(b)
			if err == nil {
				if f.CreateTime == nil {
					f.CreateTime = &cd2Timestamp{}
				}
				err = f.CreateTime.unmarshalWire(sub)
			}
		case num == 7 && typ == protowire.BytesType:
			var sub []byte
			sub, b, err = consumeWireBytes(b)
			if err == nil {
				if f.WriteTime == nil {
					f.WriteTime = &cd2Timestamp{}
				}
				err = f.WriteTime.unmarshalWire(sub)
			}
		case num == 8 && typ == protowire.BytesType:
			var sub []byte
			sub, b, err = consumeWireBytes(b)
			if err == nil {
				if f.AccessTime == nil {
					f.AccessTime = &cd2Timestamp{}
				}
				err = f.AccessTime.unmarshalWire(sub)
			}
		case num == 9 && typ == protowire.BytesType:
			var sub []byte
			sub, b, err = consumeWireBytes(b)
			if err == nil {
				if f.CloudAPI == nil {
					f.CloudAPI = &cd2CloudAPI{}
				}
				err = f.CloudAPI.unmarshalWire(sub)
			}
		case num == 14 && typ == protowire.BytesType:
			f.OriginalPath, b, err = consumeWireString(b)
		case num == 30 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			f.IsDirectory = v != 0
		case num == 31 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			f.IsRoot = v != 0
		case num == 32 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			f.IsCloudRoot = v != 0
		case num == 33 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			f.IsCloudDirectory = v != 0
		case num == 34 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			f.IsCloudFile = v != 0
		case num == 35 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			f.IsSearchResult = v != 0
		case num == 36 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			f.IsForbidden = v != 0
		case num == 37 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			f.IsLocal = v != 0
		case num == 63 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			f.CanSearch = v != 0
		case num == 64 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			f.HasDetailProperties = v != 0
		case num == 65 && typ == protowire.BytesType:
			var sub []byte
			sub, b, err = consumeWireBytes(b)
			if err == nil {
				if f.DetailProperties == nil {
					f.DetailProperties = &cd2FileDetailProperties{}
				}
				err = f.DetailProperties.unmarshalWire(sub)
			}
		case num == 66 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			f.CanOfflineDownload = v != 0
		case num == 67 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			f.CanAddShareLink = v != 0
		case num == 69 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			f.CanDeletePermanently = v != 0
		case num == 70 && typ == protowire.BytesType:
			var sub []byte
			sub, b, err = consumeWireBytes(b)
			if err == nil {
				var k uint32
				var val string
				k, val, err = unmarshalUint32StringPair(sub)
				if err == nil {
					if f.FileHashes == nil {
						f.FileHashes = make(map[uint32]string)
					}
					f.FileHashes[k] = val
				}
			}
		case num == 74 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			f.CanSyncFileChangesFromCloud = v != 0
		case num == 75 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			f.SupportOfflineDownloadManagement = v != 0
		case num == 79 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			f.CanContentSearch = v != 0
		case num == 80 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			f.ReadOnly = v != 0
		default:
			b, err = skipWireField(num, typ, b)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func unmarshalUint32StringPair(b []byte) (uint32, string, error) {
	var k uint32
	var v string
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return 0, "", protowire.ParseError(n)
		}
		b = b[n:]
		var err error
		switch {
		case num == 1 && typ == protowire.VarintType:
			var val uint64
			val, b, err = consumeWireVarint(b)
			k = uint32(val)
		case num == 2 && typ == protowire.BytesType:
			v, b, err = consumeWireString(b)
		default:
			b, err = skipWireField(num, typ, b)
		}
		if err != nil {
			return 0, "", err
		}
	}
	return k, v, nil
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
	TheFilePaths              []string
	DestPath                  string
	ConflictPolicy            int32
	ExplicitConflictPolicy    bool
	MoveAcrossClouds          bool
	HandleConflictRecursively bool
}

func (r moveFileRequest) marshalWire() []byte {
	var b []byte
	for _, p := range r.TheFilePaths {
		b = protowire.AppendTag(b, 1, protowire.BytesType)
		b = protowire.AppendString(b, p)
	}
	b = appendWireString(b, 2, r.DestPath)
	if r.ExplicitConflictPolicy || r.ConflictPolicy != 0 {
		b = protowire.AppendTag(b, 3, protowire.VarintType)
		b = protowire.AppendVarint(b, uint64(r.ConflictPolicy))
	}
	b = appendWireBool(b, 4, r.MoveAcrossClouds)
	b = appendWireBool(b, 5, r.HandleConflictRecursively)
	return b
}

func (r *moveFileRequest) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		var err error
		switch {
		case num == 1 && typ == protowire.BytesType:
			var v string
			v, b, err = consumeWireString(b)
			if err == nil {
				r.TheFilePaths = append(r.TheFilePaths, v)
			}
		case num == 2 && typ == protowire.BytesType:
			r.DestPath, b, err = consumeWireString(b)
		case num == 3 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			r.ConflictPolicy = int32(v)
			r.ExplicitConflictPolicy = true
		case num == 4 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			r.MoveAcrossClouds = v != 0
		case num == 5 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			r.HandleConflictRecursively = v != 0
		default:
			b, err = skipWireField(num, typ, b)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type copyFileRequest struct {
	TheFilePaths              []string
	DestPath                  string
	ConflictPolicy            int32
	ExplicitConflictPolicy    bool
	HandleConflictRecursively bool
}

func (r copyFileRequest) marshalWire() []byte {
	var b []byte
	for _, p := range r.TheFilePaths {
		b = protowire.AppendTag(b, 1, protowire.BytesType)
		b = protowire.AppendString(b, p)
	}
	b = appendWireString(b, 2, r.DestPath)
	if r.ExplicitConflictPolicy || r.ConflictPolicy != 0 {
		b = protowire.AppendTag(b, 3, protowire.VarintType)
		b = protowire.AppendVarint(b, uint64(r.ConflictPolicy))
	}
	b = appendWireBool(b, 5, r.HandleConflictRecursively)
	return b
}

func (r *copyFileRequest) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		var err error
		switch {
		case num == 1 && typ == protowire.BytesType:
			var v string
			v, b, err = consumeWireString(b)
			if err == nil {
				r.TheFilePaths = append(r.TheFilePaths, v)
			}
		case num == 2 && typ == protowire.BytesType:
			r.DestPath, b, err = consumeWireString(b)
		case num == 3 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			r.ConflictPolicy = int32(v)
			r.ExplicitConflictPolicy = true
		case num == 5 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			r.HandleConflictRecursively = v != 0
		default:
			b, err = skipWireField(num, typ, b)
		}
		if err != nil {
			return err
		}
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

type cd2FileRequest struct {
	Path         string
	ForceRefresh bool
}

func (r cd2FileRequest) marshalWire() []byte {
	var b []byte
	b = appendWireString(b, 1, r.Path)
	b = appendWireBool(b, 2, r.ForceRefresh)
	return b
}

func (r *cd2FileRequest) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		var err error
		switch {
		case num == 1 && typ == protowire.BytesType:
			r.Path, b, err = consumeWireString(b)
		case num == 2 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			r.ForceRefresh = v != 0
		default:
			b, err = skipWireField(num, typ, b)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type findFileByPathRequest struct {
	ParentPath string
	Path       string
}

func (r findFileByPathRequest) marshalWire() []byte {
	var b []byte
	b = appendWireString(b, 1, r.ParentPath)
	b = appendWireString(b, 2, r.Path)
	return b
}

func (r *findFileByPathRequest) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		var err error
		switch {
		case num == 1 && typ == protowire.BytesType:
			r.ParentPath, b, err = consumeWireString(b)
		case num == 2 && typ == protowire.BytesType:
			r.Path, b, err = consumeWireString(b)
		default:
			b, err = skipWireField(num, typ, b)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type searchRequest struct {
	Path                           string
	SearchFor                      string
	ForceRefresh                   bool
	FuzzyMatch                     bool
	AddResultToMountedSearchFolder bool
	ContentSearch                  bool
}

func (r searchRequest) marshalWire() []byte {
	var b []byte
	b = appendWireString(b, 1, r.Path)
	b = appendWireString(b, 2, r.SearchFor)
	b = appendWireBool(b, 3, r.ForceRefresh)
	b = appendWireBool(b, 4, r.FuzzyMatch)
	b = appendWireBool(b, 5, r.AddResultToMountedSearchFolder)
	b = appendWireBool(b, 6, r.ContentSearch)
	return b
}

func (r *searchRequest) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		var err error
		switch {
		case num == 1 && typ == protowire.BytesType:
			r.Path, b, err = consumeWireString(b)
		case num == 2 && typ == protowire.BytesType:
			r.SearchFor, b, err = consumeWireString(b)
		case num == 3 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			r.ForceRefresh = v != 0
		case num == 4 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			r.FuzzyMatch = v != 0
		case num == 5 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			r.AddResultToMountedSearchFolder = v != 0
		case num == 6 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			r.ContentSearch = v != 0
		default:
			b, err = skipWireField(num, typ, b)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type cd2SpaceInfo struct {
	TotalSpace int64
	UsedSpace  int64
	FreeSpace  int64
}

func (s cd2SpaceInfo) marshalWire() []byte {
	var b []byte
	b = appendWireVarint(b, 1, uint64(s.TotalSpace))
	b = appendWireVarint(b, 2, uint64(s.UsedSpace))
	b = appendWireVarint(b, 3, uint64(s.FreeSpace))
	return b
}

func (s *cd2SpaceInfo) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		var err error
		switch {
		case num == 1 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			s.TotalSpace = int64(v)
		case num == 2 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			s.UsedSpace = int64(v)
		case num == 3 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			s.FreeSpace = int64(v)
		default:
			b, err = skipWireField(num, typ, b)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type cd2AddSharedLinkRequest struct {
	SharedLinkURL  string
	SharedPassword string
	ToFolder       string
}

func (r cd2AddSharedLinkRequest) marshalWire() []byte {
	var b []byte
	b = appendWireString(b, 1, r.SharedLinkURL)
	b = appendWireString(b, 2, r.SharedPassword)
	b = appendWireString(b, 3, r.ToFolder)
	return b
}

func (r *cd2AddSharedLinkRequest) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		var err error
		switch {
		case num == 1 && typ == protowire.BytesType:
			r.SharedLinkURL, b, err = consumeWireString(b)
		case num == 2 && typ == protowire.BytesType:
			r.SharedPassword, b, err = consumeWireString(b)
		case num == 3 && typ == protowire.BytesType:
			r.ToFolder, b, err = consumeWireString(b)
		default:
			b, err = skipWireField(num, typ, b)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type cd2FileSystemChangeStatistics struct {
	CreateCount uint64
	DeleteCount uint64
	RenameCount uint64
}

func (s cd2FileSystemChangeStatistics) marshalWire() []byte {
	var b []byte
	b = appendWireVarint(b, 1, s.CreateCount)
	b = appendWireVarint(b, 2, s.DeleteCount)
	b = appendWireVarint(b, 3, s.RenameCount)
	return b
}

func (s *cd2FileSystemChangeStatistics) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		var err error
		switch {
		case num == 1 && typ == protowire.VarintType:
			s.CreateCount, b, err = consumeWireVarint(b)
		case num == 2 && typ == protowire.VarintType:
			s.DeleteCount, b, err = consumeWireVarint(b)
		case num == 3 && typ == protowire.VarintType:
			s.RenameCount, b, err = consumeWireVarint(b)
		default:
			b, err = skipWireField(num, typ, b)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
