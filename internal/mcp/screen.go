package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/lemon-casino/UNR/internal/thumb"
)

const (
	thumbW                = 160
	thumbH                = 90
	pixelDiffThreshold    = 16
	defaultTolerance      = 0.002 // 0.2%
	maxFrameCacheEntries  = 64
	defaultWaitPollPeriod = 250 * time.Millisecond
	// defaultInlineImageMaxBase64Bytes matches LCode's MCP_IMAGE_INLINE_BASE64_BYTES
	// (200 KiB) so default screenshots stay inline in model vision context instead
	// of being stripped to file artifacts.
	defaultInlineImageMaxBase64Bytes = 200 * 1024
)

type cachedFrame struct {
	hash   string
	gray   []uint8
	width  int
	height int
	blank  bool
}

type screenCache struct {
	mu      sync.Mutex
	byHash  map[string][]uint8
	order   []string
	vmSize  map[string][2]int
	vmFrame map[string]cachedFrame
}

func newScreenCache() *screenCache {
	return &screenCache{
		byHash:  make(map[string][]uint8),
		vmSize:  make(map[string][2]int),
		vmFrame: make(map[string]cachedFrame),
	}
}

func (c *screenCache) record(vm string, screen hostReply) cachedFrame {
	digest := sha256.Sum256([]byte(screen.Data))
	hash := hex.EncodeToString(digest[:])
	gray, _ := decodeGrayThumb(screen.Data, screen.MIMEType)
	cf := cachedFrame{
		hash:   hash,
		gray:   gray,
		width:  screen.Width,
		height: screen.Height,
		blank:  screen.Blank,
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if gray != nil {
		if _, exists := c.byHash[hash]; !exists {
			if len(c.order) >= maxFrameCacheEntries {
				oldest := c.order[0]
				c.order = c.order[1:]
				delete(c.byHash, oldest)
			}
			c.order = append(c.order, hash)
		}
		c.byHash[hash] = gray
	}
	if vm != "" {
		if screen.Width > 0 && screen.Height > 0 {
			c.vmSize[vm] = [2]int{screen.Width, screen.Height}
		}
		c.vmFrame[vm] = cf
	}
	return cf
}

func (c *screenCache) grayByHash(hash string) []uint8 {
	if hash == "" {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.byHash[hash]
}

func (c *screenCache) sizeForVM(vm string) (int, int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	sz, ok := c.vmSize[vm]
	if !ok || sz[0] <= 0 || sz[1] <= 0 {
		return 0, 0, false
	}
	return sz[0], sz[1], true
}

func (c *screenCache) lastFrameForVM(vm string) (cachedFrame, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cf, ok := c.vmFrame[vm]
	return cf, ok
}

func decodeScreenImage(encoded, mimeType string) (image.Image, error) {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(strings.TrimSpace(mimeType), "image/png") {
		return png.Decode(bytes.NewReader(raw))
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err == nil {
		return img, nil
	}
	return png.Decode(bytes.NewReader(raw))
}

func decodeGrayThumb(encoded, mimeType string) ([]uint8, bool) {
	gray, _, ok := decodeGrayThumbAndBlank(encoded, mimeType)
	return gray, ok
}

func decodeGrayThumbAndBlank(encoded, mimeType string) ([]uint8, bool, bool) {
	if encoded == "" {
		return nil, false, false
	}
	img, err := decodeScreenImage(encoded, mimeType)
	if err != nil {
		return nil, false, false
	}
	b := img.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil, false, false
	}
	blank := thumb.Blank(img)
	gray := make([]uint8, thumbW*thumbH)
	for y := range thumbH {
		sy := b.Min.Y + (y*srcH)/thumbH
		rowOff := y * thumbW
		for x := range thumbW {
			sx := b.Min.X + (x*srcW)/thumbW
			r, g, bl, _ := img.At(sx, sy).RGBA()
			luma := (299*(r>>8) + 587*(g>>8) + 114*(bl>>8)) / 1000
			gray[rowOff+x] = uint8(luma)
		}
	}
	return gray, blank, true
}

func frameDiffRatio(a, b []uint8) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 1.0
	}
	diff := 0
	for i := range a {
		d := int(a[i]) - int(b[i])
		if d < 0 {
			d = -d
		}
		if d > pixelDiffThreshold {
			diff++
		}
	}
	return float64(diff) / float64(len(a))
}

func framesDifferent(hashA string, grayA []uint8, hashB string, grayB []uint8, tolerance float64) bool {
	if grayA != nil && grayB != nil {
		return frameDiffRatio(grayA, grayB) >= tolerance
	}
	return hashA != hashB
}

func scaleScreenImage(encoded, mimeType string, scale float64) (string, string, int, int, error) {
	if scale <= 0 || scale >= 1 {
		return encoded, mimeType, 0, 0, nil
	}
	img, err := decodeScreenImage(encoded, mimeType)
	if err != nil {
		return "", "", 0, 0, err
	}
	b := img.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	dstW := max(1, int(math.Round(float64(srcW)*scale)))
	dstH := max(1, int(math.Round(float64(srcH)*scale)))
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	for y := range dstH {
		sy := b.Min.Y + (y*srcH)/dstH
		for x := range dstW {
			sx := b.Min.X + (x*srcW)/dstW
			dst.Set(x, y, img.At(sx, sy))
		}
	}
	var buf bytes.Buffer
	outMime := "image/jpeg"
	if strings.EqualFold(strings.TrimSpace(mimeType), "image/png") {
		outMime = "image/png"
		if err := png.Encode(&buf, dst); err != nil {
			return "", "", 0, 0, err
		}
	} else {
		if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 80}); err != nil {
			return "", "", 0, 0, err
		}
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), outMime, dstW, dstH, nil
}

func cropScreenImage(encoded, mimeType string, x, y, width, height int) (string, string, int, int, error) {
	if width <= 0 || height <= 0 || width > 2048 || height > 2048 {
		return "", "", 0, 0, fmt.Errorf("crop width and height must be between 1 and 2048 pixels")
	}
	img, err := decodeScreenImage(encoded, mimeType)
	if err != nil {
		return "", "", 0, 0, err
	}
	bounds := img.Bounds()
	area := image.Rect(x, y, x+width, y+height).Intersect(bounds)
	if area.Empty() {
		return "", "", 0, 0, errors.New("crop rectangle does not intersect the screen")
	}
	sub, ok := img.(interface {
		SubImage(image.Rectangle) image.Image
	})
	if !ok {
		return "", "", 0, 0, errors.New("screen image cannot be cropped")
	}
	cropped := sub.SubImage(area)
	var buf bytes.Buffer
	outMime := "image/jpeg"
	if strings.EqualFold(strings.TrimSpace(mimeType), "image/png") {
		outMime = "image/png"
		if err := png.Encode(&buf, cropped); err != nil {
			return "", "", 0, 0, err
		}
	} else {
		if err := jpeg.Encode(&buf, cropped, &jpeg.Options{Quality: 86}); err != nil {
			return "", "", 0, 0, err
		}
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), outMime, area.Dx(), area.Dy(), nil
}

func validateScale(scale float64) (float64, error) {
	if scale == 0 {
		return 1.0, nil
	}
	if math.IsNaN(scale) || math.IsInf(scale, 0) || scale < 0.25 || scale > 1.0 {
		return 0, fmt.Errorf("%w: scale must be between 0.25 and 1.0", errInvalidParams)
	}
	return scale, nil
}

func boolOrDefault(ptr *bool, fallback bool) bool {
	if ptr == nil {
		return fallback
	}
	return *ptr
}

func resolveInlineImageBudget(explicit *int, format string) (int, error) {
	if explicit != nil {
		if *explicit < 0 {
			return 0, fmt.Errorf("%w: max_base64_bytes must be >= 0", errInvalidParams)
		}
		return *explicit, nil
	}
	if strings.EqualFold(strings.TrimSpace(format), "png") {
		return 0, nil
	}
	return defaultInlineImageMaxBase64Bytes, nil
}

// fitInlineImageBudget keeps screenshot base64 payloads within maxBase64Bytes
// (default 200 KiB for JPEG, matching LCode's MCP_IMAGE_INLINE_BASE64_BYTES)
// so screenshots remain inline in the model's vision context.
func fitInlineImageBudget(encoded, mimeType string, maxBase64Bytes int) (string, string) {
	if maxBase64Bytes <= 0 || len(encoded) <= maxBase64Bytes {
		return encoded, mimeType
	}
	img, err := decodeScreenImage(encoded, mimeType)
	if err != nil {
		return encoded, mimeType
	}
	bestData, bestMime := encoded, mimeType
	tryJPEG := func(src image.Image, quality int) bool {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, src, &jpeg.Options{Quality: quality}); err != nil {
			return false
		}
		candidate := base64.StdEncoding.EncodeToString(buf.Bytes())
		if len(candidate) < len(bestData) {
			bestData = candidate
			bestMime = "image/jpeg"
		}
		return len(candidate) <= maxBase64Bytes
	}
	for _, q := range []int{75, 62, 50} {
		if tryJPEG(img, q) {
			return bestData, bestMime
		}
	}
	b := img.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 {
		return bestData, bestMime
	}
	for _, factor := range []float64{0.85, 0.72, 0.60, 0.50, 0.40} {
		dstW := max(1, int(math.Round(float64(srcW)*factor)))
		dstH := max(1, int(math.Round(float64(srcH)*factor)))
		dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
		for y := range dstH {
			sy := b.Min.Y + (y*srcH)/dstH
			for x := range dstW {
				sx := b.Min.X + (x*srcW)/dstW
				dst.Set(x, y, img.At(sx, sy))
			}
		}
		for _, q := range []int{68, 55} {
			if tryJPEG(dst, q) {
				return bestData, bestMime
			}
		}
	}
	return bestData, bestMime
}

func formatScreenResult(screen hostReply, hash string, summary string, scale float64, returnImage bool, maxBase64Bytes int) (map[string]any, error) {
	text := fmt.Sprintf("%s sha256=%s blank=%t", summary, hash, screen.Blank)
	if !returnImage || screen.Data == "" {
		return map[string]any{"content": []any{
			map[string]any{"type": "text", "text": text},
		}}, nil
	}
	data := screen.Data
	mime := screen.MIMEType
	if mime == "" {
		mime = "image/jpeg"
	}
	if scale > 0 && scale < 1.0 {
		if scaled, outMime, _, _, err := scaleScreenImage(data, mime, scale); err == nil && scaled != "" {
			data = scaled
			mime = outMime
		}
	}
	data, mime = fitInlineImageBudget(data, mime, maxBase64Bytes)
	// Keep image block first and text metadata second so Anthropic-compatible
	// gateways (and LCode's image-first renderer) always preserve inline vision.
	return map[string]any{"content": []any{
		map[string]any{"type": "image", "data": data, "mimeType": mime},
		map[string]any{"type": "text", "text": text},
	}}, nil
}

type waitOptions struct {
	VM           string
	BaselineHash string
	BaselineGray []uint8
	Mode         string // "stable", "change", "change_then_stable"
	TimeoutMS    int
	MaxTimeoutMS int
	StableMS     int
	Tolerance    float64
	AcceptBlank  bool
	RetryHostErr bool // true during vm_start boot waiting
	Scale        float64
	Format       string
	MaxWidth     int
	ReturnImage  bool
}

type waitOutcome struct {
	screen   hostReply
	frame    cachedFrame
	hasFrame bool
	timedOut bool
	mode     string
}

func (s *Server) waitScreenInternal(ctx context.Context, opts waitOptions) (waitOutcome, error) {
	if opts.VM == "" {
		return waitOutcome{}, fmt.Errorf("%w: vm is required", errInvalidParams)
	}
	maxTimeout := opts.MaxTimeoutMS
	if maxTimeout <= 0 {
		maxTimeout = 30000
	}
	if opts.TimeoutMS <= 0 {
		opts.TimeoutMS = 10000
	}
	if opts.TimeoutMS > maxTimeout || opts.StableMS < 0 || opts.StableMS > opts.TimeoutMS {
		return waitOutcome{}, fmt.Errorf("%w: timeout_ms must be between 1 and %d and stable_ms <= timeout_ms", errInvalidParams, maxTimeout)
	}
	mode := strings.ToLower(strings.TrimSpace(opts.Mode))
	if mode == "" {
		if opts.BaselineHash != "" {
			mode = "change_then_stable"
		} else {
			mode = "stable"
		}
	}
	switch mode {
	case "stable", "change", "change_then_stable":
	default:
		return waitOutcome{}, fmt.Errorf("%w: mode must be stable, change, or change_then_stable", errInvalidParams)
	}
	tol := opts.Tolerance
	if tol == 0 {
		tol = defaultTolerance
	}
	if math.IsNaN(tol) || math.IsInf(tol, 0) || tol < 0 || tol > 1 {
		return waitOutcome{}, fmt.Errorf("%w: tolerance must be between 0 and 1", errInvalidParams)
	}

	baselineHash := opts.BaselineHash
	baselineGray := opts.BaselineGray
	if baselineGray == nil && baselineHash != "" {
		baselineGray = s.screens.grayByHash(baselineHash)
	}

	waitCtx, cancel := context.WithTimeout(ctx, time.Duration(opts.TimeoutMS)*time.Millisecond)
	defer cancel()
	deadline := time.NewTimer(time.Duration(opts.TimeoutMS) * time.Millisecond)
	defer deadline.Stop()

	var (
		lastScreen  hostReply
		lastFrame   cachedFrame
		hasLast     bool
		anchor      cachedFrame
		hasAnchor   bool
		stableSince time.Time
	)

	makeTimeout := func() waitOutcome {
		return waitOutcome{
			screen:   lastScreen,
			frame:    lastFrame,
			hasFrame: hasLast,
			timedOut: true,
			mode:     mode,
		}
	}

	shotParams := screenshotParams(opts.VM, opts.Format, opts.MaxWidth)

	for {
		var screen hostReply
		err := s.host.Call(waitCtx, "host/console.screenshot", shotParams, &screen)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
				return makeTimeout(), nil
			}
			if ctx.Err() != nil {
				return waitOutcome{}, ctx.Err()
			}
			if !opts.RetryHostErr {
				return waitOutcome{}, err
			}
		} else {
			if waitCtx.Err() != nil {
				if ctx.Err() == nil {
					return makeTimeout(), nil
				}
				return waitOutcome{}, ctx.Err()
			}
			cf := s.screens.record(opts.VM, screen)
			lastScreen, lastFrame, hasLast = screen, cf, true

			if !screen.Blank || opts.AcceptBlank {
				if !hasAnchor {
					anchor = cf
					hasAnchor = true
					stableSince = time.Now()
					if baselineHash == "" && (mode == "change" || mode == "change_then_stable") {
						baselineHash = cf.hash
						baselineGray = cf.gray
					}
				} else if framesDifferent(anchor.hash, anchor.gray, cf.hash, cf.gray, tol) {
					anchor = cf
					stableSince = time.Now()
				}

				changed := true
				if mode == "change" || mode == "change_then_stable" {
					changed = framesDifferent(baselineHash, baselineGray, cf.hash, cf.gray, tol)
				}
				settled := true
				if mode == "stable" || mode == "change_then_stable" {
					settled = opts.StableMS == 0 || time.Since(stableSince) >= time.Duration(opts.StableMS)*time.Millisecond
				}
				if changed && settled {
					return waitOutcome{
						screen:   screen,
						frame:    cf,
						hasFrame: true,
						timedOut: false,
						mode:     mode,
					}, nil
				}
			}
		}

		timer := time.NewTimer(defaultWaitPollPeriod)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return waitOutcome{}, ctx.Err()
		case <-deadline.C:
			timer.Stop()
			return makeTimeout(), nil
		}
	}
}

func screenshotParams(vm, format string, maxWidth int) map[string]any {
	p := map[string]any{"vm": vm}
	if f := strings.ToLower(strings.TrimSpace(format)); f == "png" || f == "jpeg" {
		p["format"] = f
	}
	if maxWidth > 0 {
		p["max_width"] = maxWidth
	}
	return p
}

func formatWaitOutcome(out waitOutcome, timeoutMS int, scale float64, returnImage bool, maxBase64Bytes int) (map[string]any, error) {
	if out.timedOut {
		var reason string
		switch out.mode {
		case "stable":
			reason = fmt.Sprintf("Screen did not settle within %dms.", timeoutMS)
		case "change":
			reason = fmt.Sprintf("Screen did not change within %dms.", timeoutMS)
		default:
			reason = fmt.Sprintf("Screen did not change and settle within %dms.", timeoutMS)
		}
		summary := fmt.Sprintf("%s timed_out=true mode=%s", reason, out.mode)
		if !out.hasFrame {
			return map[string]any{"content": []any{
				map[string]any{"type": "text", "text": summary + " sha256= blank=false"},
			}}, nil
		}
		return formatScreenResult(out.screen, out.frame.hash, summary, scale, returnImage, maxBase64Bytes)
	}
	summary := fmt.Sprintf("Screen ready. mode=%s", out.mode)
	return formatScreenResult(out.screen, out.frame.hash, summary, scale, returnImage, maxBase64Bytes)
}

type computerActionArgs struct {
	VM             string   `json:"vm"`
	Action         string   `json:"action"`
	X              int      `json:"x"`
	Y              int      `json:"y"`
	Width          int      `json:"width"`
	Height         int      `json:"height"`
	Button         string   `json:"button"`
	Text           string   `json:"text"`
	Key            string   `json:"key"`
	Modifiers      []string `json:"modifiers"`
	X2             int      `json:"x2"`
	Y2             int      `json:"y2"`
	Delta          int      `json:"delta"`
	DurationMS     int      `json:"duration_ms"`
	Horizontal     bool     `json:"horizontal"`
	SettleMS       int      `json:"settle_ms"`
	TimeoutMS      int      `json:"timeout_ms"`
	StableMS       int      `json:"stable_ms"`
	Baseline       string   `json:"baseline_sha256"`
	Mode           string   `json:"mode"`
	Tolerance      float64  `json:"tolerance"`
	AcceptBlank    bool     `json:"accept_blank"`
	Scale          float64  `json:"scale"`
	Format         string   `json:"format"`
	MaxWidth       int      `json:"max_width"`
	MaxBase64Bytes *int     `json:"max_base64_bytes"`
	ReturnImage    *bool    `json:"return_image"`
}

func (s *Server) computerBatch(ctx context.Context, raw json.RawMessage) (any, error) {
	var args struct {
		VM             string               `json:"vm"`
		Actions        []computerActionArgs `json:"actions"`
		Scale          float64              `json:"scale"`
		Format         string               `json:"format"`
		MaxWidth       int                  `json:"max_width"`
		MaxBase64Bytes *int                 `json:"max_base64_bytes"`
		ReturnImage    *bool                `json:"return_image"`
	}
	if err := decodeArguments(raw, &args); err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.VM) == "" {
		return nil, fmt.Errorf("%w: vm is required", errInvalidParams)
	}
	if len(args.Actions) == 0 {
		return nil, fmt.Errorf("%w: actions must not be empty", errInvalidParams)
	}
	scale, err := validateScale(args.Scale)
	if err != nil {
		return nil, err
	}
	maxBase64, err := resolveInlineImageBudget(args.MaxBase64Bytes, args.Format)
	if err != nil {
		return nil, err
	}
	returnImage := boolOrDefault(args.ReturnImage, true)

	var (
		executed   int
		lastScreen hostReply
		lastFrame  cachedFrame
		hasScreen  bool
	)

	for i, step := range args.Actions {
		step.VM = args.VM
		if step.Scale == 0 {
			step.Scale = scale
		}
		if step.Format == "" {
			step.Format = args.Format
		}
		if step.MaxWidth == 0 {
			step.MaxWidth = args.MaxWidth
		}
		if step.MaxBase64Bytes == nil {
			step.MaxBase64Bytes = args.MaxBase64Bytes
		}
		act := strings.ToLower(strings.TrimSpace(step.Action))
		if act == "wait_stable" {
			baseHash := step.Baseline
			var baseGray []uint8
			if baseHash == "" {
				if hasScreen {
					baseHash = lastFrame.hash
					baseGray = lastFrame.gray
				} else if prev, ok := s.screens.lastFrameForVM(args.VM); ok {
					baseHash = prev.hash
					baseGray = prev.gray
				}
			}
			out, waitErr := s.waitScreenInternal(ctx, waitOptions{
				VM:           args.VM,
				BaselineHash: baseHash,
				BaselineGray: baseGray,
				Mode:         step.Mode,
				TimeoutMS:    step.TimeoutMS,
				StableMS:     step.StableMS,
				Tolerance:    step.Tolerance,
				AcceptBlank:  step.AcceptBlank,
				Scale:        step.Scale,
				Format:       step.Format,
				MaxWidth:     step.MaxWidth,
				ReturnImage:  false,
			})
			if waitErr != nil {
				return s.batchErrorResult(args.VM, executed, i+1, len(args.Actions), waitErr, lastScreen, lastFrame, hasScreen, scale, args.Format, args.MaxWidth, returnImage, maxBase64), nil
			}
			if out.hasFrame {
				lastScreen, lastFrame, hasScreen = out.screen, out.frame, true
			}
			executed++
			continue
		}

		res, screenOut, frameOut, gotScreen, stepErr := s.executeComputerAction(ctx, step)
		_ = res
		if stepErr != nil {
			return s.batchErrorResult(args.VM, executed, i+1, len(args.Actions), stepErr, lastScreen, lastFrame, hasScreen, scale, args.Format, args.MaxWidth, returnImage, maxBase64), nil
		}
		if gotScreen {
			lastScreen, lastFrame, hasScreen = screenOut, frameOut, true
		}
		executed++
	}

	if !hasScreen {
		var screen hostReply
		if err := s.host.Call(ctx, "host/console.screenshot", screenshotParams(args.VM, args.Format, args.MaxWidth), &screen); err == nil {
			lastScreen = screen
			lastFrame = s.screens.record(args.VM, screen)
			hasScreen = true
		}
	}
	summary := fmt.Sprintf("Batch completed (%d/%d actions).", executed, len(args.Actions))
	if !hasScreen {
		return map[string]any{"content": []any{
			map[string]any{"type": "text", "text": summary + " sha256= blank=false"},
		}}, nil
	}
	return formatScreenResult(lastScreen, lastFrame.hash, summary, scale, returnImage, maxBase64)
}

func (s *Server) batchErrorResult(vm string, executed, failedStep, total int, stepErr error, lastScreen hostReply, lastFrame cachedFrame, hasScreen bool, scale float64, format string, maxWidth int, returnImage bool, maxBase64Bytes int) map[string]any {
	if !hasScreen {
		var screen hostReply
		if err := s.host.Call(context.Background(), "host/console.screenshot", screenshotParams(vm, format, maxWidth), &screen); err == nil {
			lastScreen = screen
			lastFrame = s.screens.record(vm, screen)
			hasScreen = true
		}
	}
	summary := fmt.Sprintf("Batch failed at step %d/%d (executed=%d): %v", failedStep, total, executed, stepErr)
	if !hasScreen {
		return map[string]any{
			"isError": true,
			"content": []any{map[string]any{"type": "text", "text": summary + " sha256= blank=false"}},
		}
	}
	res, err := formatScreenResult(lastScreen, lastFrame.hash, summary, scale, returnImage, maxBase64Bytes)
	if err != nil {
		return toolError(summary)
	}
	res["isError"] = true
	return res
}
