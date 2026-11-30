package desktop

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/mediatools"
	"video-editor/internal/preferences"
	"video-editor/internal/proxy"
	"video-editor/internal/reencode"
)

type proxyResult struct {
	offer   proxy.Offer
	lease   *proxy.Lease
	cleared proxy.CacheStats
	encoder string
	err     error
}

type proxyTask struct {
	cancel     context.CancelFunc
	done       chan proxyResult
	progress   chan ffmpeg.Progress
	generation uint64
	settings   preferences.Proxy
}

type proxyControls struct {
	settings          preferences.Proxy
	cacheDraft        int32
	task              *proxyTask
	offer             *proxy.Offer
	popup             bool
	status, estimate  string
	failedEncoder     string
	progress          float32
	lease             *proxy.Lease
	retired           []*proxy.Lease
	using             bool
	restore           *deviceRecovery
	timer             *time.Timer
	hintDismissed     bool
	hintGeneration    uint64
	hintTimelineLabel string
	hintSourceLabel   string
}

func (v *Preview) proxyDirectory() (string, error) {
	if v.options.ProxyCachePath != "" {
		return v.options.ProxyCachePath, nil
	}
	return proxy.DefaultDirectory()
}

func (v *Preview) runProxyTask(operation string, work func(context.Context, func(ffmpeg.Progress)) proxyResult) {
	if v.closing || v.proxy.task != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	task := &proxyTask{cancel: cancel, done: make(chan proxyResult, 1), progress: make(chan ffmpeg.Progress, 1),
		generation: v.Source().Generation, settings: v.proxy.settings}
	v.proxy.task = task
	v.proxy.status = operation
	v.proxy.progress = 0
	go func() {
		result := work(ctx, func(p ffmpeg.Progress) {
			select {
			case <-task.progress:
			default:
			}
			task.progress <- p
			requestRedraw()
		})
		if ctx.Err() != nil {
			result.lease.Close()
			result.offer.Cached.Close()
			result = proxyResult{err: ctx.Err()}
		}
		cancel()
		task.done <- result
		requestRedraw()
	}()
}

func (v *Preview) prepareProxy() { v.prepareProxyAfter("") }

func (v *Preview) prepareProxyAfter(after string) {
	source := v.Source()
	if source.Path == "" || source.Loading || source.Error != "" {
		return
	}
	root, err := v.proxyDirectory()
	if err != nil {
		v.proxy.status = err.Error()
		return
	}
	v.proxy.failedEncoder = ""
	request := proxy.Request{Directory: root, After: after, Limit: int64(v.proxy.settings.CacheGiB) << 30, GOP: v.proxy.settings.GOP(),
		Source: source.Metadata, Tools: mediatools.Paths{FFmpeg: v.options.FFmpegPath, FFprobe: v.options.FFprobePath}}
	request.Source.Path = source.Path
	v.runProxyTask("Checking proxy encoders and estimating size…", func(ctx context.Context, _ func(ffmpeg.Progress)) proxyResult {
		offer, err := proxy.Prepare(ctx, request)
		return proxyResult{offer: offer, err: err}
	})
}

func (v *Preview) generateProxy() {
	if v.proxy.offer == nil || v.proxy.offer.NeedsSpace() {
		return
	}
	offer := *v.proxy.offer
	v.proxy.offer = nil
	profile := reencode.Profile{VideoEncoder: offer.Encoder}
	v.runProxyTask("Generating proxy · "+profile.VideoEncoderLabel()+"…", func(ctx context.Context, notify func(ffmpeg.Progress)) proxyResult {
		lease, err := proxy.Generate(ctx, offer, notify)
		return proxyResult{lease: lease, encoder: offer.Encoder, err: err}
	})
}

func (v *Preview) clearProxyCache() {
	root, err := v.proxyDirectory()
	if err != nil {
		v.proxy.status = err.Error()
		return
	}
	if !v.proxy.using && v.proxy.restore == nil {
		v.proxy.lease.Close()
		v.proxy.lease = nil
	}
	v.runProxyTask("Clearing proxy cache…", func(ctx context.Context, _ func(ffmpeg.Progress)) proxyResult {
		stats, err := proxy.Clear(ctx, root)
		return proxyResult{cleared: stats, err: err}
	})
}

func (v *Preview) updateProxy() {
	p := &v.proxy
	if t := p.task; t != nil {
		select {
		case progress := <-t.progress:
			if progress.Done {
				p.status = "Validating proxy timestamps, image and audio…"
			}
			if p.offer == nil && progress.OutputTime != nil {
				if duration := v.Source().Metadata.Duration; duration != nil && *duration > 0 {
					p.progress = min(.99, max(0, float32(*progress.OutputTime)/float32(*duration)))
				}
			}
		default:
		}
		select {
		case result := <-t.done:
			p.task = nil
			switch {
			case v.closing || t.generation != v.Source().Generation || t.settings != p.settings:
				result.lease.Close()
				result.offer.Cached.Close()
			case errors.Is(result.err, context.Canceled):
				p.status = "Proxy operation cancelled."
			case result.err != nil:
				p.status = result.err.Error()
				if errors.Is(result.err, proxy.ErrEncoder) {
					p.failedEncoder = result.encoder
				}
			case result.lease != nil || result.offer.Cached != nil:
				p.lease = result.lease
				if p.lease == nil {
					p.lease = result.offer.Cached
				}
				profile := reencode.Profile{VideoEncoder: p.lease.Encoder}
				p.status = "Proxy ready · " + profile.VideoEncoderLabel()
				v.useProxy(true)
			case result.offer.Encoder != "":
				p.offer = &result.offer
				profile := reencode.Profile{VideoEncoder: result.offer.Encoder}
				p.estimate = fmt.Sprintf("%s · estimated %.1f MiB", profile.VideoEncoderLabel(), float64(result.offer.Estimate)/(1<<20))
				p.status = ""
				p.popup = true
			default:
				p.status = fmt.Sprintf("Freed %.1f MiB. %.1f MiB in use.", float64(result.cleared.Removed)/(1<<20), float64(result.cleared.InUse)/(1<<20))
			}
		default:
		}
	}
	if p.restore == nil || v.closing || v.retiring || v.deviceRecovery != nil {
		return
	}
	var lost deviceLostError
	if errors.As(v.failure, &lost) {
		return
	}
	err := errors.Join(v.failure, p.restore.err)
	if err == nil && v.stopped {
		err = errors.New("the new preview did not open")
	}
	if err == nil && !time.Now().Before(p.restore.deadline) {
		err = errors.New("preview switch timed out")
	}
	if err == nil {
		return
	}
	p.status = err.Error()
	if p.using {
		resume := p.restore
		v.releaseProxyTransition()
		v.swapProxy(false, resume)
	} else {
		v.releaseProxyTransition()
		v.fail(err)
	}
}

func (v *Preview) useProxy(enabled bool) {
	p := &v.proxy
	if enabled == p.using || p.restore != nil || v.deviceRecovery != nil || !v.controlsAvailable() || (enabled && p.lease == nil) {
		return
	}
	v.swapProxy(enabled, v.captureDeviceRecovery(time.Now()))
}

func (v *Preview) swapProxy(enabled bool, resume *deviceRecovery) {
	p := &v.proxy
	path := v.Source().Path
	if enabled {
		path = p.lease.Path
	}
	p.using = enabled
	p.restore = resume
	resume.media, resume.move, resume.err = path, 0, nil
	resume.deadline = time.Now().Add(8 * time.Second)
	p.timer = time.AfterFunc(time.Until(resume.deadline), requestRedraw)
	v.pendingPath = path
	v.ready = false
	v.clearSequencePlayback()
	v.scrubbing, v.seekResume, v.seekFinish = false, false, 0
	v.timeline.previewAudio, v.timeline.audioRequest = previewAudioRevision{}, 0
	v.importedAudio.tail = audioTail{}
	if v.player != nil {
		v.retiring = true
		v.player.Stop()
	}
	requestRedraw()
}

func (v *Preview) releaseProxyTransition() {
	if v.proxy.timer != nil {
		v.proxy.timer.Stop()
		v.proxy.timer = nil
	}
	v.proxy.restore = nil
}

func (v *Preview) resetProxySource() {
	p := &v.proxy
	if p.task != nil {
		p.task.cancel()
	}
	v.releaseProxyTransition()
	if p.lease != nil {
		p.retired = append(p.retired, p.lease)
		p.lease = nil
	}
	p.using, p.offer, p.popup, p.status = false, nil, false, ""
	p.failedEncoder = ""
	p.hintDismissed, p.hintGeneration, p.hintTimelineLabel, p.hintSourceLabel = false, 0, "", ""
}

func (v *Preview) releaseRetiredProxies() {
	for _, lease := range v.proxy.retired {
		lease.Close()
	}
	v.proxy.retired = nil
}

func (v *Preview) changeProxySettings(settings preferences.Proxy) {
	p := &v.proxy
	if settings == p.settings || settings.Validate() != nil {
		return
	}
	if settings.Profile != p.settings.Profile {
		if p.using {
			v.useProxy(false)
		}
		if p.lease != nil {
			if v.retiring {
				p.retired = append(p.retired, p.lease)
			} else {
				p.lease.Close()
			}
			p.lease = nil
		}
	}
	previousLimit := p.settings.CacheGiB
	p.settings = settings
	if p.task != nil {
		p.task.cancel()
	}
	p.offer, p.popup, p.status = nil, false, ""
	p.failedEncoder = ""
	if v.preferences != nil {
		config := v.preferences.Snapshot().Config
		config.Proxy = settings
		v.preferences.Submit(config)
	}
	if settings.CacheGiB < previousLimit && p.task == nil {
		root, err := v.proxyDirectory()
		if err != nil {
			p.status = err.Error()
			return
		}
		v.runProxyTask("Applying proxy cache limit…", func(ctx context.Context, _ func(ffmpeg.Progress)) proxyResult {
			stats, err := proxy.Trim(ctx, root, int64(settings.CacheGiB)<<30)
			return proxyResult{cleared: stats, err: err}
		})
	}
}

func (v *Preview) drawProxySettings() {
	if !imgui.BeginMenu("Proxy") {
		return
	}
	defer imgui.EndMenu()
	p := &v.proxy
	imgui.BeginDisabledV(p.restore != nil || v.deviceRecovery != nil || p.using && !v.controlsAvailable())
	if imgui.BeginMenu("Proxy profile") {
		if imgui.MenuItemBoolV("Balanced (GOP 15)", "", p.settings.Profile == preferences.ProxyBalanced, true) {
			settings := p.settings
			settings.Profile = preferences.ProxyBalanced
			v.changeProxySettings(settings)
		}
		if imgui.MenuItemBoolV("Responsive (GOP 8)", "", p.settings.Profile == preferences.ProxyResponsive, true) {
			settings := p.settings
			settings.Profile = preferences.ProxyResponsive
			v.changeProxySettings(settings)
		}
		imgui.EndMenu()
	}
	if p.cacheDraft == 0 {
		p.cacheDraft = p.settings.CacheGiB
	}
	imgui.SetNextItemWidth(imgui.FontSize() * 11)
	imgui.InputIntV("Cache limit (GiB)", &p.cacheDraft, 1, 4, 0)
	imgui.BeginDisabledV(p.cacheDraft <= 0 || p.cacheDraft == p.settings.CacheGiB || p.task != nil)
	if imgui.Button("Apply cache limit") {
		settings := p.settings
		settings.CacheGiB = p.cacheDraft
		v.changeProxySettings(settings)
	}
	imgui.EndDisabled()
	imgui.EndDisabled()
	if imgui.MenuItemBoolV("Clear Proxy Cache", "", false, p.task == nil && p.restore == nil) {
		v.clearProxyCache()
	}
	if p.status != "" {
		imgui.TextUnformatted(p.status)
	}
}

const longGOPProxyHintThreshold = time.Second

func (v *Preview) proxyHintLabels() (timelineLabel, sourceLabel string, showTimeline, showSource bool) {
	p := &v.proxy
	if p.using || p.lease != nil || p.task != nil || p.restore != nil || !v.controlsAvailable() {
		return "", "", false, false
	}
	src := v.Source()
	if src.Loading || src.Error != "" || src.KeyframeInterval <= longGOPProxyHintThreshold || !proxy.Supported(src.Metadata) {
		return "", "", false, false
	}
	if p.hintGeneration != src.Generation {
		seconds := src.KeyframeInterval.Seconds()
		p.hintGeneration = src.Generation
		p.hintTimelineLabel = fmt.Sprintf("Scrubbing may be choppy (keyframes every %.1f s).", seconds)
		p.hintSourceLabel = fmt.Sprintf("Keyframes are ~%.1f s apart. Generate a proxy for smoother scrubbing and backward stepping.", seconds)
	}
	return p.hintTimelineLabel, p.hintSourceLabel, !p.hintDismissed, true
}

func (v *Preview) drawProxy() {
	p := &v.proxy
	imgui.Separator()
	if p.task != nil {
		imgui.TextUnformatted(p.status)
		if p.progress > 0 {
			imgui.ProgressBarV(p.progress, imgui.Vec2{X: -1}, "")
		}
		if imgui.Button("Cancel proxy operation") {
			p.task.cancel()
		}
	}
	if p.lease != nil {
		imgui.TextUnformatted("Preview source")
		imgui.BeginDisabledV(!v.controlsAvailable() || p.restore != nil)
		if imgui.RadioButtonBool("Original", !p.using) {
			v.useProxy(false)
		}
		imgui.SameLine()
		if imgui.RadioButtonBool("Proxy", p.using) {
			v.useProxy(true)
		}
		imgui.EndDisabled()
	}
	if p.task == nil && p.status != "" {
		imgui.TextUnformatted(p.status)
	}
	if _, sourceLabel, _, showSource := v.proxyHintLabels(); showSource {
		imgui.TextWrapped(sourceLabel)
	}
	imgui.BeginDisabledV(p.task != nil || !v.controlsAvailable() || p.lease != nil || p.restore != nil)
	if imgui.Button("Generate preview proxy…") {
		v.prepareProxy()
	}
	if p.failedEncoder != "" && p.failedEncoder != "libx264" && imgui.Button("Try another proxy encoder…") {
		v.prepareProxyAfter(p.failedEncoder)
	}
	imgui.EndDisabled()
}

func (v *Preview) drawProxyConfirmation() {
	p := &v.proxy
	const title = "Generate preview proxy"
	if p.popup {
		imgui.OpenPopupStr(title)
		p.popup = false
	}
	if !imgui.IsPopupOpenStr(title) {
		return
	}
	s := uiScale()
	prepareModalPopup(430 * s)
	pushModalDialogStyle()
	open := imgui.BeginPopupModalV(title, nil, imgui.WindowFlagsAlwaysAutoResize|imgui.WindowFlagsNoSavedSettings)
	popModalDialogStyle()
	if !open {
		return
	}
	defer imgui.EndPopup()
	if p.offer == nil {
		imgui.CloseCurrentPopup()
		return
	}
	pushThemeFont(themeFontMono, 12)
	imgui.TextUnformatted(p.estimate)
	popThemeFont()
	imgui.Dummy(imgui.Vec2{Y: 4 * s})
	imgui.TextDisabled("Proxies improve scrubbing and backward stepping. Export always uses the original media.")
	if p.offer.Encoder != "hevc_amf" {
		imgui.Dummy(imgui.Vec2{Y: 6 * s})
		drawNoticeCard("AMF hardware encoder is unavailable for this source. Confirm the alternate encoder below.", themeColWarn)
		if p.offer.Reason != "" && imgui.CollapsingHeaderTreeNodeFlags("Encoder details") {
			imgui.TextWrapped(p.offer.Reason)
		}
	}
	if p.offer.NeedsSpace() {
		imgui.Dummy(imgui.Vec2{Y: 6 * s})
		drawNoticeCard("Increase the proxy cache limit in Preferences -> General or free disk space, then try again.", themeColDanger)
	}
	imgui.Dummy(imgui.Vec2{Y: 10 * s})
	btnH := 28 * s
	imgui.BeginDisabledV(p.offer.NeedsSpace())
	if accentButton("Generate###proxy_confirm_go", imgui.Vec2{X: 100 * s, Y: btnH}) {
		v.generateProxy()
		imgui.CloseCurrentPopup()
	}
	imgui.EndDisabled()
	imgui.SameLineV(0, 8*s)
	if imgui.ButtonV("Cancel###proxy_confirm_cancel", imgui.Vec2{X: 80 * s, Y: btnH}) || imgui.IsKeyPressedBoolV(imgui.KeyEscape, false) {
		p.offer = nil
		imgui.CloseCurrentPopup()
	}
}
