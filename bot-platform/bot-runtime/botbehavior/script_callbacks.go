package botbehavior

import (
	"time"

	"kiemthe/bot-platform/bot-runtime/gsscript"
)

type scriptCallbackSubscriber interface {
	HandleScriptCallback(event gsscript.CallbackEvent, now time.Time) bool
}

func (b *Bot) addScriptCallbackSubscriber(subscriber scriptCallbackSubscriber) {
	if b == nil || subscriber == nil {
		return
	}
	b.scriptCallbacks = append(b.scriptCallbacks, subscriber)
}
