package storage

import (
	"context"
	"errors"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/config"
)

// InstanceID returns a stable identity of the storage namespace the client operates on.
// local: "local:<real root>", cd2: "cd2:<host:port>", 115: "115:<uid>". Empty when unknown.
func InstanceID(cfg config.AppConfig, client Client) string {
	if client != nil {
		if p, ok := client.(InstanceIDProvider); ok {
			if id := strings.TrimSpace(p.StorageInstanceID()); id != "" {
				return id
			}
		}
	}
	backend := strings.ToLower(strings.TrimSpace(cfg.Backend))
	if client != nil && client.BackendName() != "" {
		backend = strings.ToLower(strings.TrimSpace(client.BackendName()))
	}
	switch backend {
	case config.BackendLocal:
		root := strings.TrimSpace(cfg.LocalRoot)
		if root == "" {
			return ""
		}
		return "local:" + strings.ReplaceAll(root, `\`, "/")
	case config.Backend115:
		cred, err := Parse115Cookie(cfg.Cookies115)
		if err != nil || cred == nil {
			return ""
		}
		return accountScope(cred.UID)
	case config.BackendCD2, "":
		target, _ := NormalizeCd2Address(cfg.Cd2Address)
		if target == "" {
			return ""
		}
		return "cd2:" + strings.ToLower(target)
	}
	return ""
}

func accountScope(uid string) string {
	account, _, _ := strings.Cut(uid, "_")
	if account == "" {
		return ""
	}
	return "115:" + account
}

func (c *P115Client) StorageInstanceID() string {
	if c == nil || c.cred == nil {
		return ""
	}
	return accountScope(c.cred.UID)
}

func (c *Cd2Client) StorageInstanceID() string {
	if c == nil || c.target == "" {
		return ""
	}
	return "cd2:" + strings.ToLower(c.target)
}

// DeleteFileChecked spends the operation budget before consulting the live object.
// A second delay between the identity check and the write would invalidate the check.
func DeleteFileChecked(ctx context.Context, client Client, id string, pacer *Pacer, what string, verify func() error) error {
	if verify == nil {
		return errors.New("缺少删除前的文件身份校验")
	}
	if err := pacer.Act(ctx, what); err != nil {
		return err
	}
	if pacer != nil && pacer.DryRun {
		return nil
	}
	if err := verify(); err != nil {
		return err
	}
	if sd, ok := client.(SafeDeleteClient); ok {
		return sd.DeleteFile(ctx, id, nil, what)
	}
	if client.BackendName() == config.BackendLocal {
		return errors.New("当前客户端无法保证只删除文件")
	}
	return client.Delete(ctx, []string{id}, nil, what)
}
