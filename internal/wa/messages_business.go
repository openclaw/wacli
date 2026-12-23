package wa

import (
	"encoding/json"
	"strings"

	waProto "go.mau.fi/whatsmeow/binary/proto"
)

func extractBusinessText(m *waProto.Message, pm *ParsedMessage) {
	switch {
	case m.GetProductMessage() != nil:
		pm.PartialPayload = "productMessage"
	case m.GetOrderMessage() != nil:
		pm.PartialPayload = "orderMessage"
	}
	if tmpl := m.GetTemplateMessage(); tmpl != nil {
		if hydrated := hydratedTemplate(tmpl); hydrated != nil {
			if pm.Text == "" {
				pm.Text = businessText(hydrated.GetHydratedTitleText(), hydrated.GetHydratedContentText(), hydrated.GetHydratedFooterText())
			}
			for i, hb := range hydrated.GetHydratedButtons() {
				index := hydratedButtonIndex(hb, i)
				if btn := hb.GetUrlButton(); btn != nil {
					pm.Buttons = append(pm.Buttons, Button{
						Type:        "url",
						DisplayText: strings.TrimSpace(btn.GetDisplayText()),
						URL:         strings.TrimSpace(btn.GetURL()),
						Index:       index,
					})
				} else if btn := hb.GetQuickReplyButton(); btn != nil {
					pm.Buttons = append(pm.Buttons, Button{
						Type:         "quick_reply",
						DisplayText:  strings.TrimSpace(btn.GetDisplayText()),
						ID:           strings.TrimSpace(btn.GetID()),
						ResponseType: "template_button_reply",
						Index:        index,
					})
				} else if btn := hb.GetCallButton(); btn != nil {
					pm.Buttons = append(pm.Buttons, Button{
						Type:        "call",
						DisplayText: strings.TrimSpace(btn.GetDisplayText()),
						PhoneNumber: strings.TrimSpace(btn.GetPhoneNumber()),
						Index:       index,
					})
				}
			}
		} else if im := tmpl.GetInteractiveMessageTemplate(); im != nil {
			if pm.Text == "" {
				pm.Text = interactiveText(im)
			}
			appendNativeFlowButtons(pm, im)
		}
	}

	if btn := m.GetButtonsMessage(); btn != nil {
		if pm.Text == "" {
			pm.Text = businessText(btn.GetText(), btn.GetContentText(), btn.GetFooterText())
		}
		for i, b := range btn.GetButtons() {
			if b.GetNativeFlowInfo() != nil || b.GetType() == waProto.ButtonsMessage_Button_NATIVE_FLOW {
				pm.PartialPayload = "nativeFlowButton"
				continue
			}
			if bt := b.GetButtonText(); bt != nil {
				dt := strings.TrimSpace(bt.GetDisplayText())
				if dt != "" {
					pm.Buttons = append(pm.Buttons, Button{
						Type:         "quick_reply",
						DisplayText:  dt,
						ID:           strings.TrimSpace(b.GetButtonID()),
						ResponseType: "buttons_response",
						Index:        i + 1,
					})
				}
			}
		}
	}

	if resp := m.GetButtonsResponseMessage(); resp != nil && pm.Text == "" {
		pm.Text = resp.GetSelectedDisplayText()
	}

	if im := m.GetInteractiveMessage(); im != nil {
		if pm.Text == "" {
			pm.Text = interactiveText(im)
		}
		appendNativeFlowButtons(pm, im)
	}

	if resp := m.GetInteractiveResponseMessage(); resp != nil {
		if pm.Text == "" {
			pm.Text = strings.TrimSpace(resp.GetBody().GetText())
		}
		if resp.GetNativeFlowResponseMessage() != nil {
			pm.PartialPayload = "nativeFlowResponse"
		}
	}

	if list := m.GetListMessage(); list != nil {
		if list.GetProductListInfo() != nil || list.GetListType() == waProto.ListMessage_PRODUCT_LIST {
			pm.PartialPayload = "productListInfo"
		}
		if pm.Text == "" {
			pm.Text = businessText(list.GetTitle(), list.GetDescription(), "")
		}
		if bt := strings.TrimSpace(list.GetButtonText()); bt != "" {
			pm.Buttons = append(pm.Buttons, Button{Type: "list", DisplayText: bt})
		}
		rowIndex := 0
		for _, sec := range list.GetSections() {
			for _, row := range sec.GetRows() {
				dt := strings.TrimSpace(row.GetTitle())
				if dt == "" {
					continue
				}
				rowIndex++
				pm.Buttons = append(pm.Buttons, Button{
					Type:         "list_row",
					DisplayText:  dt,
					ID:           strings.TrimSpace(row.GetRowID()),
					Description:  strings.TrimSpace(row.GetDescription()),
					ResponseType: "list_response",
					Index:        rowIndex,
				})
			}
		}
	}

	if lr := m.GetListResponseMessage(); lr != nil && pm.Text == "" {
		pm.Text = strings.TrimSpace(lr.GetTitle())
		if pm.Text == "" {
			pm.Text = lr.GetSingleSelectReply().GetSelectedRowID()
		}
	}

	if tbr := m.GetTemplateButtonReplyMessage(); tbr != nil && pm.Text == "" {
		pm.Text = tbr.GetSelectedDisplayText()
	}
}

func hydratedTemplate(tmpl *waProto.TemplateMessage) *waProto.TemplateMessage_HydratedFourRowTemplate {
	if h := tmpl.GetHydratedFourRowTemplate(); h != nil {
		return h
	}
	return tmpl.GetHydratedTemplate()
}

func hydratedButtonIndex(btn *waProto.HydratedTemplateButton, fallback int) int {
	if btn != nil && btn.Index != nil {
		return int(btn.GetIndex()) + 1
	}
	return fallback + 1
}

func appendNativeFlowButtons(pm *ParsedMessage, im *waProto.InteractiveMessage) {
	switch {
	case im.GetHeader().GetProductMessage() != nil:
		pm.PartialPayload = "productMessage"
	case im.GetShopStorefrontMessage() != nil:
		pm.PartialPayload = "shopStorefrontMessage"
	case im.GetCollectionMessage() != nil:
		pm.PartialPayload = "collectionMessage"
	case im.GetCarouselMessage() != nil:
		pm.PartialPayload = "carouselMessage"
	case im.GetNativeFlowMessage().GetMessageParamsJSON() != "":
		pm.PartialPayload = "nativeFlowMessage"
	}
	for i, btn := range im.GetNativeFlowMessage().GetButtons() {
		if b, ok := nativeFlowButton(btn, i+1); ok {
			pm.Buttons = append(pm.Buttons, b)
		} else {
			pm.PartialPayload = "nativeFlowButton"
		}
	}
}

func nativeFlowButton(btn *waProto.InteractiveMessage_NativeFlowMessage_NativeFlowButton, index int) (Button, bool) {
	name := strings.TrimSpace(btn.GetName())
	raw := strings.TrimSpace(btn.GetButtonParamsJSON())
	if raw == "" {
		return Button{}, false
	}
	switch name {
	case "cta_url":
		var p struct {
			DisplayText string `json:"display_text"`
			URL         string `json:"url"`
		}
		if json.Unmarshal([]byte(raw), &p) == nil && (p.DisplayText != "" || p.URL != "") {
			return Button{Type: "url", DisplayText: strings.TrimSpace(p.DisplayText), URL: strings.TrimSpace(p.URL), Index: index}, true
		}
	case "quick_reply":
		var p struct {
			DisplayText string `json:"display_text"`
			ID          string `json:"id"`
		}
		if json.Unmarshal([]byte(raw), &p) == nil && p.DisplayText != "" {
			return Button{Type: "quick_reply", DisplayText: strings.TrimSpace(p.DisplayText), ID: strings.TrimSpace(p.ID), ResponseType: "interactive_response", Index: index}, true
		}
	case "cta_call":
		var p struct {
			DisplayText string `json:"display_text"`
			PhoneNumber string `json:"phone_number"`
		}
		if json.Unmarshal([]byte(raw), &p) == nil && p.DisplayText != "" {
			return Button{Type: "call", DisplayText: strings.TrimSpace(p.DisplayText), PhoneNumber: strings.TrimSpace(p.PhoneNumber), Index: index}, true
		}
	}
	return Button{}, false
}

func interactiveText(im *waProto.InteractiveMessage) string {
	return businessText(im.GetHeader().GetTitle(), im.GetBody().GetText(), im.GetFooter().GetText())
}

func businessText(title, body, footer string) string {
	var parts []string
	if title = strings.TrimSpace(title); title != "" {
		parts = append(parts, title)
	}
	if body = strings.TrimSpace(body); body != "" {
		parts = append(parts, body)
	}
	if footer = strings.TrimSpace(footer); footer != "" {
		parts = append(parts, "["+footer+"]")
	}
	return strings.Join(parts, "\n")
}
