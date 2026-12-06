package updater

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"
)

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

	targetName := strings.TrimPrefix(strings.TrimSpace(opts.TargetName), "/")
	if targetName == "" {
		targetName = strings.TrimPrefix(inspect.Name, "/")
	}
	if targetName == "" {
		targetName = "kurakeep"
	}

	createPayload, extraNetworks := buildRecreatePayload(inspect, opts.NewImage)
	backupName := fmt.Sprintf("%s-rollback-%d", targetName, time.Now().Unix())

	log.Printf("[self-update] stopping old container %s (%s)", targetName, inspect.ID)
	if err := dc.StopContainer(ctx, inspect.ID, 15); err != nil {
		return fmt.Errorf("stop old container: %w", err)
	}

	renamed := false
	rollback := func(cause error) error {
		log.Printf("[self-update] update failed (%v), attempting automatic rollback...", cause)
		if renamed {
			if rbErr := dc.RenameContainer(ctx, inspect.ID, targetName); rbErr != nil {
				log.Printf("[self-update] rollback rename warning: %v", rbErr)
			}
		}
		if rbErr := dc.StartContainer(ctx, inspect.ID); rbErr != nil {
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
			_ = dc.RemoveContainer(ctx, newID, true)
			return rollback(fmt.Errorf("attach extra network %s: %w", netAttach.name, err))
		}
	}

	if err := dc.StartContainer(ctx, newID); err != nil {
		_ = dc.RemoveContainer(ctx, newID, true)
		return rollback(fmt.Errorf("start new container: %w", err))
	}

	log.Printf("[self-update] verifying new container %s stability...", newID)
	if err := waitForStableContainer(ctx, dc, newID, opts.HealthPollInterval, opts.HealthWaitDuration); err != nil {
		_ = dc.RemoveContainer(ctx, newID, true)
		return rollback(fmt.Errorf("new container failed health check: %w", err))
	}

	if err := dc.RemoveContainer(ctx, inspect.ID, true); err != nil {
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

	if inspect.HostConfig != nil {
		payload["HostConfig"] = deepCloneMap(inspect.HostConfig)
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
