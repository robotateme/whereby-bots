package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

//go:embed dom.js
var roomScript string

const domChangedBinding = "__wherebyBotDOMChanged"

const watchRoomDOM = `binding => {
  if (window !== window.top) return;
  let scheduled = false;
  new MutationObserver(() => {
    if (scheduled) return;
    scheduled = true;
    setTimeout(() => {
      scheduled = false;
      globalThis[binding]('');
    }, 750);
  }).observe(document, {
    subtree: true, childList: true, characterData: true, attributes: true,
    attributeFilter: ['aria-label', 'aria-hidden', 'aria-disabled', 'aria-checked', 'disabled', 'hidden', 'class', 'style'],
  });
}`

const fileMediaAudio = `(() => {
  if (location.origin !== 'https://whereby.com' || !navigator.mediaDevices) return;
  const capture = navigator.mediaDevices.getUserMedia.bind(navigator.mediaDevices);
  navigator.mediaDevices.getUserMedia = constraints => {
    if (!constraints?.audio) return capture(constraints);
    const audio = constraints.audio === true ? {} : constraints.audio;
    return capture({...constraints, audio: {...audio, echoCancellation: false, noiseSuppression: false, autoGainControl: false}});
  };
})();`

// Canvas frames and WebAudio work in background tabs, unlike <video> blob URLs,
// whose loading Chrome suspends until the tab becomes visible.
const tabMediaScript = `(payload) => {
  const sources = payload.frames.map(b => 'data:image/jpeg;base64,' + b);
  const original = MediaDevices.prototype.getUserMedia;
  if (!original) return;
  const report = {calls: 0, errors: [], tracks: [], added: []};
  globalThis.__wherebyBotMediaReport = () => ({
    calls: report.calls,
    errors: report.errors.slice(-5),
    tracks: report.tracks.map(t => ({kind: t.kind, readyState: t.readyState,
      muted: t.muted, enabled: t.enabled, settings: t.getSettings()})),
    added: report.added.slice(0, 5),
  });
  const OriginalPC = window.RTCPeerConnection;
  const pcs = [];
  if (OriginalPC) {
    const WrappedPC = function(...args) {
      const pc = new OriginalPC(...args);
      pcs.push(pc);
      return pc;
    };
    WrappedPC.prototype = OriginalPC.prototype;
    window.RTCPeerConnection = WrappedPC;
    const addTrack = OriginalPC.prototype.addTrack;
    OriginalPC.prototype.addTrack = function(track, ...rest) {
      report.added.push({kind: track.kind, readyState: track.readyState});
      return addTrack.call(this, track, ...rest);
    };
  }
  globalThis.__wherebyBotPeerConnections = () => pcs;
  const decode = (b64, type) => {
    const binary = atob(b64), bytes = new Uint8Array(binary.length);
    for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
    return new Blob([bytes], {type});
  };
  const audioTrack = async () => {
    const AudioCtx = window.AudioContext || window.webkitAudioContext;
    if (!AudioCtx || !payload.audio) return null;
    const ac = new AudioCtx();
    ac.resume().catch(() => {});
    const dest = ac.createMediaStreamDestination();
    try {
      const decoded = await ac.decodeAudioData(await decode(payload.audio, 'audio/mpeg').arrayBuffer());
      const src = ac.createBufferSource();
      src.buffer = decoded; src.loop = true;
      src.connect(dest); src.start();
    } catch (e) {
      const osc = ac.createOscillator();
      const gain = ac.createGain();
      gain.gain.value = 0;
      osc.connect(gain).connect(dest); osc.start();
    }
    return dest.stream.getAudioTracks()[0] || null;
  };
  let capture;
  MediaDevices.prototype.getUserMedia = function(constraints) {
    report.calls++;
    const audio = !!constraints?.audio;
    const videoWant = !!constraints?.video;
    if (!audio && !videoWant) return original.call(this, constraints);
    if (!capture) {
      capture = (async () => {
        const canvas = document.createElement('canvas');
        canvas.width = payload.width; canvas.height = payload.height;
        const ctx = canvas.getContext('2d');
        const imgs = await Promise.all(sources.map(src => new Promise((resolve, reject) => {
          const img = new Image();
          img.onload = () => resolve(img);
          img.onerror = () => reject(new Error('virtual camera frame decode failed'));
          img.src = src;
        })));
        let idx = 0;
        ctx.drawImage(imgs[0], 0, 0, canvas.width, canvas.height);
        const stream = canvas.captureStream(payload.fps);
        setInterval(() => {
          idx = (idx + 1) % imgs.length;
          ctx.drawImage(imgs[idx], 0, 0, canvas.width, canvas.height);
        }, 1000 / payload.fps);
        const tracks = [...stream.getVideoTracks()];
        const mic = await audioTrack();
        if (mic) tracks.push(mic);
        return new MediaStream(tracks);
      })().catch(err => {
        report.errors.push(String(err));
        throw err;
      });
    }
    return capture.then(stream => {
      const tracks = stream.getTracks().filter(
        t => (t.kind === 'video' && videoWant) || (t.kind === 'audio' && audio));
      report.tracks = tracks;
      return new MediaStream(tracks);
    });
  };
}`

type roomSetup struct {
	hasMedia   bool
	grantMedia bool
	watch      bool
	mediaClip  string
}

type roomPage struct {
	name      string
	hasMedia  bool
	lowData   bool
	mediaClip bool
	changes   <-chan struct{}
	lastKnock *string
}

func prepareRoomPage(ctx context.Context, tab browserTab, cancelTab context.CancelFunc, session session, setup roomSetup) (roomPage, error) {
	name, _ := json.Marshal(session.Nickname)
	room := roomPage{name: string(name), hasMedia: setup.hasMedia, lowData: session.lowData,
		mediaClip: setup.mediaClip != "", lastKnock: new(string)}
	if setup.watch {
		changes := make(chan struct{}, 1)
		room.changes = changes
		chromedp.ListenTarget(tab.Context, func(event any) {
			if call, ok := event.(*runtime.EventBindingCalled); ok && call.Name == domChangedBinding {
				select {
				case changes <- struct{}{}:
				default:
				}
			}
		})
	}
	err := initializeChrome(ctx, tab.Context, cancelTab, chromedp.ActionFunc(func(ctx context.Context) error {
		executor := cdp.WithExecutor(ctx, chromedp.FromContext(ctx).Browser)
		for _, permission := range []string{"microphone", "camera"} {
			descriptor := &browser.PermissionDescriptor{Name: permission}
			params := browser.SetPermission(descriptor, browser.PermissionSettingDenied)
			if setup.grantMedia {
				params = browser.SetPermission(descriptor, browser.PermissionSettingGranted).WithOrigin("https://whereby.com")
			}
			if err := params.Do(executor); err != nil {
				return fmt.Errorf("set %s permission: %w", permission, err)
			}
		}
		script := "globalThis.__wherebyBotStep = (" + roomScript + ");"
		if setup.mediaClip != "" {
			script += fmt.Sprintf("\n(%s)(%s);", tabMediaScript, setup.mediaClip)
		} else if setup.hasMedia {
			script += "\n" + fileMediaAudio
		}
		if setup.watch {
			if err := runtime.AddBinding(domChangedBinding).Do(ctx); err != nil {
				return fmt.Errorf("register DOM change listener: %w", err)
			}
			script += fmt.Sprintf("\n(%s)(%q);", watchRoomDOM, domChangedBinding)
		}
		_, err := page.AddScriptToEvaluateOnNewDocument(script).Do(ctx)
		return err
	}))
	return room, err
}

const domSnapshotScript = `(() => {
  const visible = el => el.getClientRects().length && getComputedStyle(el).visibility !== 'hidden';
  const label = e => (e.getAttribute('aria-label') || e.textContent || e.value || e.title || '').trim().slice(0, 80);
  const buttons = [...document.querySelectorAll('button,[role="button"],input[type="submit"]')]
    .map(e => ({label: label(e), visible: visible(e), disabled: !!e.disabled, ariaDisabled: e.getAttribute('aria-disabled')}))
    .filter(e => e.label)
    .slice(0, 30);
  return {text: (document.body?.innerText || '').slice(0, 600), buttons};
})()`

func (room roomPage) snapshot(ctx context.Context, log *slog.Logger) {
	snap, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var dom struct {
		Text    string `json:"text"`
		Buttons []struct {
			Label        string  `json:"label"`
			Visible      bool    `json:"visible"`
			Disabled     bool    `json:"disabled"`
			AriaDisabled *string `json:"ariaDisabled"`
		} `json:"buttons"`
	}
	if err := chromedp.Run(snap, chromedp.Evaluate(domSnapshotScript, &dom)); err != nil {
		return
	}
	raw, err := json.Marshal(dom)
	if err == nil {
		log.Warn("DOM_SNAPSHOT", "dom", string(raw))
	}
}

const mediaStatusScript = `(async () => {
  const report = globalThis.__wherebyBotMediaReport?.() || {};
  const pcs = globalThis.__wherebyBotPeerConnections?.() || [];
  const outbound = [];
  for (const pc of pcs) {
    if (pc.connectionState === 'closed') continue;
    try {
      const stats = await pc.getStats();
      stats.forEach(s => {
        if (s.type === 'outbound-rtp' && s.kind === 'video') {
          outbound.push({framesEncoded: s.framesEncoded, framesPerSecond: s.framesPerSecond,
            frameWidth: s.frameWidth, frameHeight: s.frameHeight, bytesSent: s.bytesSent,
            active: s.active, state: pc.connectionState});
        }
      });
    } catch (e) {
      outbound.push({error: String(e)});
    }
  }
  return {...report, peers: pcs.length, outboundVideo: outbound};
})()`

func (room roomPage) mediaStatus(ctx context.Context, log *slog.Logger) {
	status, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var raw json.RawMessage
	err := chromedp.Run(status, chromedp.ActionFunc(func(ctx context.Context) error {
		result, exp, err := runtime.Evaluate(mediaStatusScript).WithReturnByValue(true).WithAwaitPromise(true).Do(ctx)
		if err != nil {
			return err
		}
		if exp != nil {
			return exp
		}
		raw = json.RawMessage(result.Value)
		return nil
	}))
	if err != nil {
		log.Warn("MEDIA_STATUS_FAILED", "error", err)
		return
	}
	log.Info("MEDIA_STATUS", "media", string(raw))
}

func (room roomPage) observe(ctx context.Context, phase string, done map[string]bool, log *slog.Logger) (string, error) {
	flags, _ := json.Marshal(done)
	expression := fmt.Sprintf("globalThis.__wherebyBotStep(%s,%q,%s,%t,%t)", room.name, phase, flags, room.hasMedia, room.lowData)
	var result struct {
		State   string `json:"state"`
		Blocked string `json:"blocked"`
		Knock   *struct {
			Reason string   `json:"reason"`
			Labels []string `json:"labels"`
		} `json:"knock"`
		Click *struct {
			X float64 `json:"x"`
			Y float64 `json:"y"`
		} `json:"click"`
	}
	if err := chromedp.Run(ctx, chromedp.Evaluate(expression, &result)); err != nil {
		return "", err
	}
	if phase == joinPhase && !done["KNOCK"] && room.lastKnock != nil {
		reason, labels := "", []string(nil)
		if result.Knock != nil && result.Knock.Reason != "ready" {
			reason, labels = result.Knock.Reason, result.Knock.Labels
		} else if result.Blocked != "" {
			reason, labels = "covered", []string{result.Blocked}
		}
		key := reason + ":" + strings.Join(labels, "|")
		if reason != "" && *room.lastKnock != key {
			*room.lastKnock = key
			log.Warn("KNOCK_UNAVAILABLE", "reason", reason, "labels", labels)
		}
	}
	if result.Click != nil {
		if err := chromedp.Run(ctx, chromedp.MouseClickXY(result.Click.X, result.Click.Y)); err != nil {
			return "", fmt.Errorf("%s: %w", result.State, err)
		}
	}
	switch result.State {
	case "MIC_ON", "CAMERA_ON", "LOW_DATA_SETTINGS", "LOW_DATA_ADVANCED", "LOW_DATA_TOGGLE", "LOW_DATA_ENABLED":
		log.Info(result.State)
		done[result.State] = true
		return "CONNECTED", nil
	default:
		return result.State, nil
	}
}
