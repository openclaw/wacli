package wa

import (
	"slices"
	"sync"

	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
)

const (
	sentByMetaAI       = "meta"
	sentByThirdPartyAI = "third_party"
)

const maxAIMarks = 2048

type aiMarkKey struct {
	chat, sender types.JID
	id           types.MessageID
}

type aiMarks struct {
	mu    sync.Mutex
	marks map[aiMarkKey]string
	order []aiMarkKey
}

func (a *aiMarks) observe(cli *whatsmeow.Client, node *waBinary.Node) {
	var mark string
	bot := node.GetChildByTag("bot")
	switch bot.AttrGetter().OptionalString("biz_bot") {
	case "1":
		mark = sentByMetaAI
	case "3":
		mark = sentByThirdPartyAI
	default:
		return
	}
	source, err := cli.DangerousInternals().ParseMessageSource(node, true)
	if err != nil {
		return
	}
	key := aiMarkKey{source.Chat, source.Sender.ToNonAD(), node.AttrGetter().OptionalString("id")}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.marks == nil {
		a.marks = make(map[aiMarkKey]string)
	}
	if i := slices.Index(a.order, key); i >= 0 {
		a.order = slices.Delete(a.order, i, i+1)
	} else if len(a.order) == maxAIMarks {
		delete(a.marks, a.order[0])
		a.order = a.order[1:]
	}
	a.marks[key] = mark
	a.order = append(a.order, key)
}

func (c *Client) SentByAI(info types.MessageInfo) string {
	c.aiMarks.mu.Lock()
	defer c.aiMarks.mu.Unlock()
	return c.aiMarks.marks[aiMarkKey{info.Chat, info.Sender.ToNonAD(), info.ID}]
}

func applyHistoryAIMark(hist *waProto.WebMessageInfo, pm *ParsedMessage) {
	if hist.GetIs1PBizBotMessage() && !pm.Revoked && pm.ID == hist.GetKey().GetID() {
		pm.SentByAI = sentByMetaAI
	}
}
