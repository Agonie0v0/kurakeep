package updater

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"path"
	"sort"
	"strings"
	"time"
)

const rollbackOpTimeout = 60 * time.Second

// HelperOptions configures the one-shot self-update container replacement flow.
type HelperOptions struct {
	TargetID           string
	TargetName         string
	NewImage           string
	DockerSock         string
	Client             *DockerClient
	SettleDelay        time.Duration
	HealthPollInterval time.Duration
	HealthWaitDuration time.Duration
}

// RunSelfUpdateHelper replaces TargetID with a newly created container running NewImage,
// verifies startup stability, and automatically rolls back to the backup container on failure.
func RunSelfUpdateHelper(ctx context.Context, opts HelperOptions) error {
	if strings.TrimSpace(opts.TargetID) == "" {
		return fmt.Errorf("self-update-helper: target-id 不能为空")
	}
	if strings.TrimSpace(opts.NewImage) == "" {
		return fmt.Errorf("self-update-helper: new-image 不能为空")
	}
	if opts.SettleDelay <= 0 {
		opts.SettleDelay = 1500 * time.Millisecond
	}
	if opts.HealthPollInterval <= 0 {
		opts.HealthPollInterval = 1500 * time.Millisecond
	}
	if opts.HealthWaitDuration <= 0 {
		opts.HealthWaitDuration = 30 * time.Second
	}

	dc := opts.Client
	if dc == nil {
		dc = NewDockerClient(opts.DockerSock)
	}

	// Allow the parent container time to flush HTTP response & SSE events before stopping it.
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(opts.SettleDelay):
	}

	inspect, err := dc.InspectContainer(ctx, opts.TargetID)
	if err != nil {
		return fmt.Errorf("inspect target container %s: %w", opts.TargetID, err)
	}
	if err := validatePersistentDataMount(inspect); err != nil {
		return err
	}

	var oldImageConfig map[string]any
	if strings.TrimSpace(inspect.Image) != "" {
		if _, imgCfg, imgErr := dc.inspectImageDetail(ctx, inspect.Image); imgErr == nil {
			oldImageConfig = imgCfg
		}
	}

	targetName := strings.TrimPrefix(strings.TrimSpace(opts.TargetName), "/")
	if targetName == "" {
		targetName = strings.TrimPrefix(inspect.Name, "/")
	}
	if targetName == "" {
		targetName = "kurakeep"
	}

	createPayload, extraNetworks := buildRecreatePayloadWithOldImage(inspect, oldImageConfig, opts.NewImage)
	backupName := fmt.Sprintf("%s-rollback-%d", targetName, time.Now().Unix())

	log.Printf("[self-update] stopping old container %s (%s)", targetName, inspect.ID)
	if err := dc.StopContainer(ctx, inspect.ID, 15); err != nil {
		return fmt.Errorf("stop old container: %w", err)
	}

	cleanupContainer := func(id string) error {
		cleanCtx, cancel := context.WithTimeout(context.Background(), rollbackOpTimeout)
		defer cancel()
		return dc.RemoveContainer(cleanCtx, id, true)
	}

	renamed := false
	rollback := func(cause error) error {
		log.Printf("[self-update] update failed (%v), attempting automatic rollback...", cause)
		rbCtx, cancel := context.WithTimeout(context.Background(), rollbackOpTimeout)
		defer cancel()
		if renamed {
			if rbErr := dc.RenameContainer(rbCtx, inspect.ID, targetName); rbErr != nil {
				log.Printf("[self-update] rollback rename warning: %v", rbErr)
			}
		}
		if rbErr := dc.StartContainer(rbCtx, inspect.ID); rbErr != nil {
			return fmt.Errorf("%w (自动回滚旧容器也失败: %v)", cause, rbErr)
		}
		return fmt.Errorf("%w (已自动回滚并重启旧版本容器)", cause)
	}

	if err := dc.RenameContainer(ctx, inspect.ID, backupName); err != nil {
		return rollback(fmt.Errorf("rename old container to backup %s: %w", backupName, err))
	}
	renamed = true

	log.Printf("[self-update] creating new container %s from image %s", targetName, opts.NewImage)
	newID, err := dc.CreateContainer(ctx, targetName, createPayload)
	if err != nil {
		return rollback(fmt.Errorf("create new container: %w", err))
	}

	for _, netAttach := range extraNetworks {
		connectBody := make(map[string]any, len(netAttach.payload)+1)
		for k, v := range netAttach.payload {
			connectBody[k] = v
		}
		connectBody["Container"] = newID
		if err := dc.ConnectNetwork(ctx, netAttach.name, connectBody); err != nil {
			_ = cleanupContainer(newID)
			return rollback(fmt.Errorf("attach extra network %s: %w", netAttach.name, err))
		}
	}

	if err := dc.StartContainer(ctx, newID); err != nil {
		_ = cleanupContainer(newID)
		return rollback(fmt.Errorf("start new container: %w", err))
	}

	log.Printf("[self-update] verifying new container %s stability...", newID)
	if err := waitForStableContainer(ctx, dc, newID, opts.HealthPollInterval, opts.HealthWaitDuration); err != nil {
		_ = cleanupContainer(newID)
		return rollback(fmt.Errorf("new container failed health check: %w", err))
	}

	if err := cleanupContainer(inspect.ID); err != nil {
		log.Printf("[self-update] warning: cleanup backup container %s failed: %v", backupName, err)
	}
	log.Printf("[self-update] container %s updated to %s (%s) successfully", targetName, opts.NewImage, newID)
	return nil
}

type networkAttachment struct {
	name    string
	payload map[string]any
}

func buildRecreatePayload(inspect *ContainerInspectRaw, newImage string) (map[string]any, []networkAttachment) {
	return buildRecreatePayloadWithOldImage(inspect, nil, newImage)
}

func buildRecreatePayloadWithOldImage(inspect *ContainerInspectRaw, oldImageConfig map[string]any, newImage string) (map[string]any, []networkAttachment) {
	payload := make(map[string]any)
	shortID := inspect.ID
	if len(shortID) > 12 {
		shortID = shortID[:12]
	}

	if inspect.Config != nil {
		cloned := deepCloneMap(inspect.Config)
		for k, v := range cloned {
			payload[k] = v
		}
	}
	payload["Image"] = newImage
	if hn, ok := payload["Hostname"].(string); ok && shortID != "" && hn == shortID {
		delete(payload, "Hostname")
	}

	// Do not overwrite the new image's Entrypoint or WorkingDir with old image defaults
	// unless the user explicitly customized them on the container.
	if oldImageConfig != nil {
		if equalCommandSlice(payload["Entrypoint"], oldImageConfig["Entrypoint"]) {
			delete(payload, "Entrypoint")
		}
		if equalTrimmedStr(payload["WorkingDir"], oldImageConfig["WorkingDir"]) {
			delete(payload, "WorkingDir")
		}
	} else {
		if isDefaultImageEntrypoint(payload["Entrypoint"]) {
			delete(payload, "Entrypoint")
		}
		if isDefaultImageWorkingDir(payload["WorkingDir"]) {
			delete(payload, "WorkingDir")
		}
	}

	if inspect.HostConfig != nil {
		hostCfg := deepCloneMap(inspect.HostConfig)
		if secOpt, ok := inspect.HostConfig["SecurityOpt"]; ok && nonEmptySliceAny(secOpt) {
			hostCfg["SecurityOpt"] = deepCloneValue(secOpt)
		}
		if groupAdd, ok := inspect.HostConfig["GroupAdd"]; ok && nonEmptySliceAny(groupAdd) {
			hostCfg["GroupAdd"] = deepCloneValue(groupAdd)
		}
		payload["HostConfig"] = hostCfg
	}

	// Docker create accepts only one primary endpoint in NetworkingConfig; extra networks must use /networks/{name}/connect.
	netMode := ""
	if hc := inspect.HostConfig; hc != nil {
		if nm, ok := hc["NetworkMode"].(string); ok {
			netMode = strings.TrimSpace(nm)
		}
	}

	var extraNets []networkAttachment
	if len(inspect.NetworkSettings.Networks) > 0 && !strings.HasPrefix(netMode, "container:") && netMode != "host" && netMode != "none" {
		names := make([]string, 0, len(inspect.NetworkSettings.Networks))
		for n := range inspect.NetworkSettings.Networks {
			names = append(names, n)
		}
		sort.Strings(names)

		primaryName := ""
		if netMode != "" && netMode != "default" {
			if _, ok := inspect.NetworkSettings.Networks[netMode]; ok {
				primaryName = netMode
			}
		}
		if primaryName == "" {
			primaryName = names[0]
		}

		if ep := sanitizeEndpointConfig(inspect.NetworkSettings.Networks[primaryName], shortID); ep != nil {
			payload["NetworkingConfig"] = map[string]any{
				"EndpointsConfig": map[string]any{
					primaryName: ep,
				},
			}
		}

		for _, n := range names {
			if n == primaryName {
				continue
			}
			ep := sanitizeEndpointConfig(inspect.NetworkSettings.Networks[n], shortID)
			connectBody := map[string]any{
				"Container": "",
			}
			if ep != nil {
				connectBody["EndpointConfig"] = ep
			}
			extraNets = append(extraNets, networkAttachment{
				name:    n,
				payload: connectBody,
			})
		}
	}

	// Defer injecting new Container ID into ConnectNetwork payloads in caller.
	for i := range extraNets {
		delete(extraNets[i].payload, "Container")
	}
	return payload, extraNets
}

func sanitizeEndpointConfig(raw map[string]any, shortOldID string) map[string]any {
	if raw == nil {
		return map[string]any{}
	}
	out := make(map[string]any)
	if ipam, ok := raw["IPAMConfig"]; ok && ipam != nil {
		out["IPAMConfig"] = ipam
	}
	if links, ok := raw["Links"]; ok && links != nil {
		out["Links"] = links
	}
	if drv, ok := raw["DriverOpts"]; ok && drv != nil {
		out["DriverOpts"] = drv
	}
	if rawAliases, ok := raw["Aliases"].([]any); ok && len(rawAliases) > 0 {
		filtered := make([]string, 0, len(rawAliases))
		for _, a := range rawAliases {
			s, ok := a.(string)
			if !ok || s == "" || (shortOldID != "" && s == shortOldID) {
				continue
			}
			filtered = append(filtered, s)
		}
		if len(filtered) > 0 {
			out["Aliases"] = filtered
		}
	}
	return out
}

func waitForStableContainer(
	ctx context.Context,
	dc *DockerClient,
	id string,
	pollInterval time.Duration,
	maxWait time.Duration,
) error {
	deadline := time.Now().Add(maxWait)
	consecutiveOK := 0
	var firstStartedAt string

	for {
		inspect, err := dc.InspectContainer(ctx, id)
		if err == nil && inspect != nil {
			if inspect.State.ExitCode != 0 && !inspect.State.Running {
				return fmt.Errorf("container exited immediately with code %d (%s)", inspect.State.ExitCode, inspect.State.Error)
			}
			if inspect.State.Running && !inspect.State.Restarting && inspect.State.ExitCode == 0 {
				if firstStartedAt == "" {
					firstStartedAt = inspect.State.StartedAt
				}
				if inspect.State.StartedAt != firstStartedAt {
					// StartedAt jumped -> crash-restart loop
					return fmt.Errorf("container restarted unexpectedly during startup check")
				}
				consecutiveOK++
				if consecutiveOK >= 3 {
					return nil
				}
			} else {
				consecutiveOK = 0
				firstStartedAt = ""
			}
		}

		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for container %s to stabilize", id)
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pollInterval):
		}
	}
}

func deepCloneMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	b, err := json.Marshal(src)
	if err != nil {
		return nil
	}
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

func toStringSliceAny(v any) ([]string, bool) {
	if v == nil {
		return nil, true
	}
	switch raw := v.(type) {
	case []string:
		return raw, true
	case []any:
		out := make([]string, 0, len(raw))
		for _, item := range raw {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	default:
		return nil, false
	}
}

func equalCommandSlice(a, b any) bool {
	sa, okA := toStringSliceAny(a)
	sb, okB := toStringSliceAny(b)
	if !okA || !okB || len(sa) != len(sb) {
		return false
	}
	for i := range sa {
		if sa[i] != sb[i] {
			return false
		}
	}
	return true
}

func equalTrimmedStr(a, b any) bool {
	sa, _ := a.(string)
	sb, _ := b.(string)
	return strings.TrimSpace(sa) == strings.TrimSpace(sb)
}

func isDefaultImageEntrypoint(v any) bool {
	s, ok := toStringSliceAny(v)
	if !ok {
		return false
	}
	if len(s) == 0 {
		return true
	}
	return len(s) == 1 && strings.TrimSpace(s[0]) == "/usr/local/bin/kurakeep"
}

func isDefaultImageWorkingDir(v any) bool {
	if v == nil {
		return true
	}
	s, ok := v.(string)
	if !ok {
		return false
	}
	trimmed := strings.TrimSpace(s)
	return trimmed == "" || trimmed == "/"
}

func cleanContainerPosixPath(p string) string {
	s := strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
	if s == "" {
		return ""
	}
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	cleaned := path.Clean(s)
	if cleaned == "." {
		return "/"
	}
	return cleaned
}

func containerDataDir(inspect *ContainerInspectRaw) string {
	const defaultDir = "/data"
	if inspect == nil || inspect.Config == nil {
		return defaultDir
	}
	envs, ok := toStringSliceAny(inspect.Config["Env"])
	if !ok {
		return defaultDir
	}
	var rinseFallback string
	for _, entry := range envs {
		eq := strings.IndexByte(entry, '=')
		if eq <= 0 {
			continue
		}
		key := strings.TrimSpace(entry[:eq])
		val := strings.TrimSpace(entry[eq+1:])
		if val == "" {
			continue
		}
		switch key {
		case "KURAKEEP_DATA_DIR":
			if cleaned := cleanContainerPosixPath(val); cleaned != "" && cleaned != "/" {
				return cleaned
			}
		case "RINSE_DATA_DIR":
			if cleaned := cleanContainerPosixPath(val); cleaned != "" && cleaned != "/" {
				rinseFallback = cleaned
			}
		}
	}
	if rinseFallback != "" {
		return rinseFallback
	}
	return defaultDir
}

func mountCoversTarget(mountDst, targetDir string) bool {
	dst := cleanContainerPosixPath(mountDst)
	target := cleanContainerPosixPath(targetDir)
	if dst == "" || dst == "/" || target == "" || target == "/" {
		return false
	}
	return target == dst || strings.HasPrefix(target, dst+"/")
}

func parseDockerBindSpec(spec string) (source, destination string, ok bool) {
	s := strings.TrimSpace(spec)
	if s == "" {
		return "", "", false
	}
	// Strip optional trailing :<options> (e.g. :rw, :ro, :z, :rslave) when the last segment is not a path.
	if lastColon := strings.LastIndexByte(s, ':'); lastColon > 0 {
		tail := s[lastColon+1:]
		if tail != "" && !strings.HasPrefix(tail, "/") && !strings.HasPrefix(tail, `\`) {
			// Ensure there is still a container destination ":/" earlier in the string.
			if strings.Contains(s[:lastColon], ":/") {
				s = s[:lastColon]
			}
		}
	}
	sepIdx := strings.LastIndex(s, ":/")
	if sepIdx <= 0 {
		return "", "", false
	}
	src := strings.TrimSpace(s[:sepIdx])
	dst := cleanContainerPosixPath(s[sepIdx+1:])
	if src == "" || dst == "" {
		return "", "", false
	}
	return src, dst, true
}

func isAnonymousVolumeName(name string) bool {
	trimmed := strings.TrimSpace(name)
	if len(trimmed) != 64 {
		return false
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func validatePersistentDataMount(inspect *ContainerInspectRaw) error {
	dataDir := containerDataDir(inspect)
	if inspect == nil {
		return fmt.Errorf("拒绝执行自更新：无法校验数据目录 %s 挂载配置", dataDir)
	}

	if inspect.HostConfig != nil {
		if binds, ok := toStringSliceAny(inspect.HostConfig["Binds"]); ok {
			for _, b := range binds {
				src, dst, valid := parseDockerBindSpec(b)
				if valid && src != "" && !isAnonymousVolumeName(src) && mountCoversTarget(dst, dataDir) {
					return nil
				}
			}
		}
		if rawMounts, ok := inspect.HostConfig["Mounts"].([]any); ok {
			for _, item := range rawMounts {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				typ, _ := m["Type"].(string)
				src, _ := m["Source"].(string)
				dst, _ := m["Target"].(string)
				if dst == "" {
					dst, _ = m["Destination"].(string)
				}
				typ = strings.ToLower(strings.TrimSpace(typ))
				src = strings.TrimSpace(src)
				if !mountCoversTarget(dst, dataDir) || src == "" {
					continue
				}
				if typ == "bind" {
					return nil
				}
				if typ == "volume" && !isAnonymousVolumeName(src) {
					return nil
				}
			}
		}
	}

	for _, mt := range inspect.Mounts {
		if !mountCoversTarget(mt.Destination, dataDir) {
			continue
		}
		typ := strings.ToLower(strings.TrimSpace(mt.Type))
		if typ == "bind" && strings.TrimSpace(mt.Source) != "" {
			return nil
		}
		if typ == "volume" {
			volName := strings.TrimSpace(mt.Name)
			if volName != "" && !isAnonymousVolumeName(volName) {
				return nil
			}
		}
	}

	return fmt.Errorf("拒绝执行自更新：数据目录 %s 未配置持久化目录绑定或命名卷（当前为匿名卷或容器临时层），重建容器会导致数据库丢失", dataDir)
}
