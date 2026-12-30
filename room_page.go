package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"log/slog"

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

type roomPage struct {
	name     string
	hasMedia bool
	lowData  bool
	changes  <-chan struct{}
}

func prepareRoomPage(ctx context.Context, tab browserTab, cancelTab context.CancelFunc, session session, hasMedia, watch bool) (roomPage, error) {
	name, _ := json.Marshal(session.Nickname)
	room := roomPage{name: string(name), hasMedia: hasMedia, lowData: session.lowData}
	if watch {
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
			if room.hasMedia {
				params = browser.SetPermission(descriptor, browser.PermissionSettingGranted).WithOrigin("https://whereby.com")
			}
			if tab.id != "" {
				params = params.WithBrowserContextID(tab.id)
			}
			if err := params.Do(executor); err != nil {
				return fmt.Errorf("set %s permission: %w", permission, err)
			}
		}
		script := "globalThis.__wherebyBotStep = (" + roomScript + ");"
		if room.hasMedia {
			script += "\n" + fileMediaAudio
		}
		if watch {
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

func (room roomPage) observe(ctx context.Context, phase string, done map[string]bool, log *slog.Logger) (string, error) {
	flags, _ := json.Marshal(done)
	expression := fmt.Sprintf("globalThis.__wherebyBotStep(%s,%q,%s,%t,%t)", room.name, phase, flags, room.hasMedia, room.lowData)
	var result struct {
		State string `json:"state"`
		Click *struct {
			X float64 `json:"x"`
			Y float64 `json:"y"`
		} `json:"click"`
	}
	if err := chromedp.Run(ctx, chromedp.Evaluate(expression, &result)); err != nil {
		return "", err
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
