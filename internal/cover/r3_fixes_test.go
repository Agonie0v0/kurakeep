package cover

import (
	"context"
	"net/netip"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/netguard"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestR3SafeMediaInputTargetBlocksCloudMetadataSSRF(t *testing.T) {
	origLookup := netguard.LookupNetIP
	t.Cleanup(func() { netguard.LookupNetIP = origLookup })
	netguard.LookupNetIP = func(ctx context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "169.254.169.254.nip.io":
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		case "aliyun-meta.evil.test":
			return []netip.Addr{netip.MustParseAddr("100.100.100.200")}, nil
		default:
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		}
	}

	cap := &Capturer{FFmpegPath: "nonexistent-ffmpeg-bin", FFprobePath: "nonexistent-ffprobe-bin"}

	blocked := []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://100.100.100.200/latest/meta-data/",
		"http://[fd00:ec2::254]/latest/meta-data/",
		"http://2852039166/latest/",
		"http://0251.0376.0251.0376/latest/",
		"http://0.0.0.0/video.mp4",
		"http://metadata.google.internal/computeMetadata/v1/",
		"http://169.254.169.254.nip.io/latest/",
		"https://aliyun-meta.evil.test/video.mp4",
	}
	for _, raw := range blocked {
		src := &storage.DownloadSource{URL: raw}
		if _, _, err := safeMediaInputTarget(src); err == nil {
			t.Errorf("safeMediaInputTarget(%q) = nil, want error", raw)
		}
		if _, err := cap.ProbeDuration(context.Background(), src); err == nil {
			t.Errorf("ProbeDuration(%q) = nil, want error", raw)
		}
		if _, err := cap.ProbeMediaInfo(context.Background(), src); err == nil {
			t.Errorf("ProbeMediaInfo(%q) = nil, want error", raw)
		}
		if _, err := cap.CaptureAt(context.Background(), src, 1.0); err == nil {
			t.Errorf("CaptureAt(%q) = nil, want error", raw)
		}
	}

	// Loopback and private LAN URLs remain allowed.
	for _, allowed := range []string{
		"http://127.0.0.1:19798/static/video.mp4",
		"http://192.168.1.50:8080/video.mkv",
		"https://cdn.example.com/video.mp4",
	} {
		target, isLocal, err := safeMediaInputTarget(&storage.DownloadSource{URL: allowed})
		if err != nil || isLocal || target != allowed {
			t.Errorf("safeMediaInputTarget(%q) = (%q, %v, %v), want allowed", allowed, target, isLocal, err)
		}
	}
}
