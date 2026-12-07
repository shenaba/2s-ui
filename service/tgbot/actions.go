package tgbot

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/logger"
	"github.com/shenaba/2s-ui/service"
	"github.com/shenaba/2s-ui/service/notify"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"gorm.io/gorm"
)

// clientListLimit bounds how many buttons one listing renders. Telegram caps a
// keyboard's size, and a panel with hundreds of clients would blow past it.
// Whatever is dropped is always reported -- a silently truncated list reads as
// if it were the whole thing.
const clientListLimit = 20

func onCallback(ctx context.Context, b *bot.Bot, q *models.CallbackQuery) {
	chatID := callbackChat(q)
	r, boundClient := roleOf(chatID)
	if chatID == 0 || r == roleNone {
		logger.Warning("tgbot: ignoring a callback from unauthorised chat ", chatID)
		return
	}
	// Answered before the action runs, not after it: an unanswered callback
	// leaves a spinner on the button until Telegram times it out, and the
	// actions worth pressing are the slow ones -- a database upload, a QR
	// render, a core restart. Deferring this until they finished meant the
	// answer arrived after the spinner had already timed out, against a
	// callback id Telegram had expired. Failing to answer is cosmetic, so it
	// must not stop the action either.
	if _, err := b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{CallbackQueryID: q.ID}); err != nil {
		logger.Debug("tgbot: answering the callback failed: ", err)
	}

	data := q.Data
	if r == roleClient {
		onClientCallback(ctx, b, chatID, boundClient, data)
		return
	}

	switch {
	case strings.HasPrefix(data, staticPrefix):
		onStaticCallback(ctx, b, chatID, strings.TrimPrefix(data, staticPrefix))
	case strings.HasPrefix(data, payloadPrefix):
		payload, ok := payloads.get(strings.TrimPrefix(data, payloadPrefix))
		if !ok {
			// The store is in memory, so a panel restart invalidates every
			// button already on someone's screen. Say so rather than doing
			// nothing, which is indistinguishable from a broken bot.
			reply(ctx, b, chatID, t("expired", nil), mainMenu())
			return
		}
		onPayloadCallback(ctx, b, chatID, payload)
	}
}

// onClientCallback handles the buttons an end user is sent.
//
// None of them carries a client name: every one acts on the client roleOf
// resolved from the chat. That is the same rule the message path follows -- with
// no name in the input there is nothing to point at somebody else's account --
// and it is why the link buttons here carry only an index.
func onClientCallback(ctx context.Context, b *bot.Bot, chatID int64, name, data string) {
	switch {
	case data == staticPrefix+"self":
		sendSelfUsage(ctx, b, chatID, name)
	case data == staticPrefix+"self.links":
		sendClientLinks(ctx, b, chatID, name, true)
	case strings.HasPrefix(data, payloadPrefix):
		payload, ok := payloads.get(strings.TrimPrefix(data, payloadPrefix))
		if !ok {
			reply(ctx, b, chatID, t("expired", nil), nil)
			return
		}
		verb, arg, _ := strings.Cut(payload, "|")
		if verb != "selflink" {
			return
		}
		index, err := strconv.Atoi(arg)
		if err != nil {
			return
		}
		sendClientLink(ctx, b, chatID, name, index, true)
	}
}

func onStaticCallback(ctx context.Context, b *bot.Bot, chatID int64, action string) {
	// A button press navigates away from whatever was in progress, exactly as a
	// typed command does. Without this a bind prompt left behind by an earlier
	// tap stayed live, and the next bare number the operator sent for something
	// else was swallowed as its answer. The contact picker is left alone --
	// only an explicit cancel withdraws a binding -- which is why the disarm
	// has to read the form before it goes. The two actions that raise a form
	// set it again in the switch below.
	//
	// onPayloadCallback does the same for the buttons that carry an argument;
	// the two have to stay in step, because between them they are every button
	// this bot draws.
	cancelled := action == "cancel" && disarmBindPrompt(ctx, b, chatID)
	forms.clear(chatID)

	switch action {
	case "status":
		reply(ctx, b, chatID, service.StatusDigest(botLang()), mainMenu())
	case "nodes":
		reply(ctx, b, chatID, nodesText(), mainMenu())
	case "clients":
		sendClientList(ctx, b, chatID, "", 0)
	case "client.search":
		forms.set(chatID, stepClientSearch, clientDraft{})
		reply(ctx, b, chatID, t("client.searchPrompt", nil), nil)
	case "online":
		reply(ctx, b, chatID, onlineText(), mainMenu())
	case "inbounds":
		reply(ctx, b, chatID, inboundsText(), mainMenu())
	case "traffic":
		reply(ctx, b, chatID, trafficText(), mainMenu())
	case "bans":
		reply(ctx, b, chatID, bansText(), bansMenu())
	case "bans.confirm":
		reply(ctx, b, chatID, t("bans.confirmClear", nil),
			confirmKeyboard(staticPrefix+"bans.clear"))
	case "bans.clear":
		var guard service.LoginGuardService
		if err := guard.ClearAll(); err != nil {
			reply(ctx, b, chatID, t("err.save", p("detail", err.Error())), mainMenu())
			return
		}
		reply(ctx, b, chatID, t("bans.cleared", nil), mainMenu())
	case "backup":
		sendBackup(ctx, b, chatID)
	case "core.confirm":
		reply(ctx, b, chatID, t("core.confirm", nil),
			confirmKeyboard(staticPrefix+"core.restart"))
	case "core.restart":
		var configService service.ConfigService
		if err := configService.RestartCore(); err != nil {
			reply(ctx, b, chatID, t("core.failed", p("detail", err.Error())), mainMenu())
			return
		}
		reply(ctx, b, chatID, t("core.restarted", nil), mainMenu())
	case "client.new":
		forms.set(chatID, stepClientName, clientDraft{})
		reply(ctx, b, chatID, t("form.name", nil), nil)
	case "cancel":
		// A cancelled binding has already been answered by the removal above,
		// and the card that raised the prompt still carries its own buttons --
		// a second "cancelled" with the menu under it would only repeat itself.
		if cancelled {
			return
		}
		reply(ctx, b, chatID, t("cancelled", nil), mainMenu())
	}
}

// onPayloadCallback handles the actions that carry an argument. The payload is
// verb|argument; a trailing ! on the verb means the operator has confirmed.
func onPayloadCallback(ctx context.Context, b *bot.Bot, chatID int64, payload string) {
	verb, arg, _ := strings.Cut(payload, "|")
	// The same rule onStaticCallback follows, and the half that matters more:
	// tapping a client's name is a payload callback, so without this a bind
	// prompt raised for one client stayed live while another client's card was
	// on screen, and the next number typed bound the one no longer being looked
	// at. The picker is left alone here too -- only an explicit cancel
	// withdraws a binding.
	//
	// client.create! is the exception: it is the confirm button for the very
	// form it is about to read. bind needs no exception, because it replaces
	// the form immediately afterwards.
	if verb != "client.create!" {
		forms.clear(chatID)
	}

	switch verb {
	case "client":
		sendClientCard(ctx, b, chatID, arg)

	case "clients":
		// offset|query, and the query may itself contain a separator.
		offsetText, query, _ := strings.Cut(arg, "|")
		offset, err := strconv.Atoi(offsetText)
		if err != nil {
			offset = 0
		}
		sendClientList(ctx, b, chatID, query, offset)

	case "toggle":
		c, err := findClient(arg)
		if err != nil {
			reply(ctx, b, chatID, err.Error(), mainMenu())
			return
		}
		key := "client.confirmToggleOff"
		if !c.Enable {
			key = "client.confirmToggleOn"
		}
		// A confirmation is where the wrong client costs the most, so it names
		// the client the way the list does.
		reply(ctx, b, chatID, t(key, p("name", notify.ClientLabel(c.Name, c.Desc))),
			confirmKeyboard(payloadPrefix+payloads.put("toggle!|"+arg)))
	case "toggle!":
		applyClient(ctx, b, chatID, arg, func(c *model.Client) (string, map[string]string) {
			c.Enable = !c.Enable
			if c.Enable {
				return "client.doneEnabled", nil
			}
			return "client.doneDisabled", nil
		})

	case "reset":
		c, err := findClient(arg)
		if err != nil {
			reply(ctx, b, chatID, err.Error(), mainMenu())
			return
		}
		reply(ctx, b, chatID, t("client.confirmReset", p("name", notify.ClientLabel(c.Name, c.Desc))),
			confirmKeyboard(payloadPrefix+payloads.put("reset!|"+arg)))
	case "reset!":
		applyClient(ctx, b, chatID, arg, func(c *model.Client) (string, map[string]string) {
			c.Up, c.Down = 0, 0
			return "client.doneReset", nil
		})

	case "links":
		sendClientLinks(ctx, b, chatID, arg, false)
	case "link":
		// index|name, and the name goes last because it is the part that may
		// itself contain the separator.
		indexText, name, _ := strings.Cut(arg, "|")
		index, err := strconv.Atoi(indexText)
		if err != nil {
			reply(ctx, b, chatID, t("expired", nil), mainMenu())
			return
		}
		sendClientLink(ctx, b, chatID, name, index, false)

	case "bind":
		c, err := findClient(arg)
		if err != nil {
			reply(ctx, b, chatID, err.Error(), mainMenu())
			return
		}
		// Stored on the draft's Name because that is the field a typed answer
		// resolves against; nothing else about the draft is used here. The
		// picker answer carries its own client id and does not need it.
		forms.set(chatID, stepBindTgId, clientDraft{Name: c.Name})
		sendBindPrompt(ctx, b, chatID, *c)

	case "client.create!":
		createClient(ctx, b, chatID)
	}
}

func confirmKeyboard(confirmData string) models.ReplyMarkup {
	return &models.InlineKeyboardMarkup{
		InlineKeyboard: [][]models.InlineKeyboardButton{{
			{Text: t("btn.confirm", nil), CallbackData: confirmData},
			{Text: t("btn.cancel", nil), CallbackData: staticPrefix + "cancel"},
		}},
	}
}

// callbackChat prefers the chat the message was posted in; a callback whose
// message is inaccessible (too old for Telegram to include) still carries the
// user, and for a private bot the two are the same.
func callbackChat(q *models.CallbackQuery) int64 {
	if q.Message.Message != nil {
		return q.Message.Message.Chat.ID
	}
	return q.From.ID
}

// findClient reads one client by name. Only a missing row is "not found": a
// read that failed (a busy database mid-restart) says so, rather than telling
// the operator a client they can see in the panel does not exist.
func findClient(name string) (*model.Client, error) {
	var c model.Client
	err := database.GetDB().Model(model.Client{}).Where("name = ?", name).First(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errors.New(t("client.notFound", p("name", name)))
	}
	if err != nil {
		return nil, errors.New(t("err.read", p("detail", err.Error())))
	}
	return &c, nil
}

// applyClient mutates one client and saves it.
//
// The write goes through ConfigService.Save, the same entry point the HTTP API
// uses. Writing the row directly would skip the Changes audit entry, skip the
// LastUpdate bump that pushes the new state to every open panel over the
// websocket, and skip the inbound reload -- leaving the panel showing one thing
// while the core enforces another.
func applyClient(ctx context.Context, b *bot.Bot, chatID int64, name string, mutate func(*model.Client) (string, map[string]string)) {
	applyClientWith(ctx, b, chatID, name, mainMenu(), mutate)
}

// applyClientWith is applyClient with the keyboard the outcome carries.
//
// The binding flow needs its own: it puts a reply keyboard up to offer the
// contact picker, and a reply keyboard is not dismissed by an inline one -- so
// without a ReplyKeyboardRemove on the way out, a "choose from contacts" button
// sits under the input box long after the binding is done.
func applyClientWith(ctx context.Context, b *bot.Bot, chatID int64, name string, markup models.ReplyMarkup, mutate func(*model.Client) (string, map[string]string)) {
	reply(ctx, b, chatID, editClient(chatID, name, mutate), markup)
}

// editClient loads a client, applies mutate and saves it, returning the message
// to answer with -- success and failure alike, already translated.
//
// Split from the reply so a caller that has to serialise the read-modify-write
// can hold its lock across just the database work and answer Telegram outside
// it: a send is a round trip on a 60s client, which is not something to make
// another operator wait behind. See bindClient.
func editClient(chatID int64, name string, mutate func(*model.Client) (string, map[string]string)) string {
	c, err := findClient(name)
	if err != nil {
		// Already a translated sentence -- findClient builds it from
		// client.notFound.
		return err.Error()
	}
	doneKey, extra := mutate(c)

	data, err := json.Marshal(c)
	if err != nil {
		return t("err.save", p("detail", err.Error()))
	}
	if err := save(chatID, "clients", "edit", data); err != nil {
		return t("err.save", p("detail", err.Error()))
	}
	params := p("name", notify.ClientLabel(c.Name, c.Desc))
	for k, v := range extra {
		params[k] = v
	}
	return t(doneKey, params)
}

func save(chatID int64, obj, act string, data json.RawMessage) error {
	var configService service.ConfigService
	var nodeSync service.NodeSyncService

	actor := "tgbot:" + strconv.FormatInt(chatID, 10)
	if _, err := configService.Save(obj, act, data, "", actor, botHostname(), ""); err != nil {
		return err
	}
	// The same fan-out the v1 API performs, for the same reason: without it a
	// client change reaches the nodes only at the next hourly reconcile.
	if obj == "clients" || obj == "inbounds" {
		nodeSync.MarkAllDirty()
		go nodeSync.ReconcileDirtyOnline()
	}
	return nil
}

// botHostname is what generated share links are built against.
//
// There is no HTTP request here to take a Host header from, so the configured
// web domain is the only real answer. Falling back to the machine name keeps
// links from being built against an empty string, but such a link is only
// useful on a LAN -- a panel handing out client links should have its domain
// set regardless.
func botHostname() string {
	var settingService service.SettingService
	if domain, err := settingService.GetWebDomain(); err == nil && domain != "" {
		return domain
	}
	return notify.Host()
}

// sendClientList shows the clients closest to needing attention, which is what
// an operator reaching for this on their phone is nearly always after.
// sendClientList renders one page of clients, optionally narrowed by a search
// term. Past a couple of hundred clients the rest were simply unreachable from
// the bot: the first page was all anyone could see.
func sendClientList(ctx context.Context, b *bot.Bot, chatID int64, query string, offset int) {
	if offset < 0 {
		offset = 0
	}
	var total int64
	if err := clientSearch(query).Count(&total).Error; err != nil {
		reply(ctx, b, chatID, t("err.read", p("detail", err.Error())), mainMenu())
		return
	}
	if total == 0 {
		key := "client.listEmpty"
		if query != "" {
			key = "client.searchEmpty"
		}
		reply(ctx, b, chatID, t(key, p("query", query)), mainMenu())
		return
	}
	if offset >= int(total) {
		offset = 0
	}

	var clients []model.Client
	// Disabled first, then soonest to expire. The CASE keeps unlimited clients
	// (expiry 0) at the end instead of sorting them to the front as the
	// smallest value. Name breaks the tie so paging is stable -- without a
	// total order two pages can repeat one row and skip another.
	err := clientSearch(query).
		Order("enable ASC, CASE WHEN expiry > 0 THEN expiry ELSE 9223372036854775807 END ASC, name ASC").
		Offset(offset).Limit(clientListLimit).Find(&clients).Error
	if err != nil {
		reply(ctx, b, chatID, t("err.read", p("detail", err.Error())), mainMenu())
		return
	}

	var rows [][]models.InlineKeyboardButton
	var text strings.Builder
	if query != "" {
		text.WriteString(t("client.searchTitle", p("query", query)))
	} else {
		text.WriteString(t("client.listTitle", nil))
	}
	picks := make([]models.InlineKeyboardButton, 0, len(clients))
	for _, c := range clients {
		text.WriteString("\n" + clientLine(c))
		picks = append(picks, models.InlineKeyboardButton{
			Text:         pickLabel(c),
			CallbackData: payloadPrefix + payloads.put("client|"+c.Name),
		})
	}
	rows = append(rows, buttonGrid(picks)...)

	end := offset + len(clients)
	if int64(end) < total || offset > 0 {
		text.WriteString("\n\n" + t("client.range", p(
			"from", strconv.Itoa(offset+1), "to", strconv.Itoa(end),
			"total", strconv.FormatInt(total, 10))))
	}

	var nav []models.InlineKeyboardButton
	if offset > 0 {
		nav = append(nav, models.InlineKeyboardButton{
			Text:         t("btn.prev", nil),
			CallbackData: payloadPrefix + payloads.put(clientPagePayload(query, offset-clientListLimit)),
		})
	}
	if int64(end) < total {
		nav = append(nav, models.InlineKeyboardButton{
			Text:         t("btn.next", nil),
			CallbackData: payloadPrefix + payloads.put(clientPagePayload(query, end)),
		})
	}
	if len(nav) > 0 {
		rows = append(rows, nav)
	}

	rows = append(rows, []models.InlineKeyboardButton{
		{Text: t("btn.search", nil), CallbackData: staticPrefix + "client.search"},
		{Text: t("btn.menu", nil), CallbackData: staticPrefix + "status"},
	})
	reply(ctx, b, chatID, text.String(), &models.InlineKeyboardMarkup{InlineKeyboard: rows})
}

// clientSearch selects the clients a search term matches: by name, by the
// description that names them to a person (#261), by remark or by group.
//
// Called afresh for every query rather than built once and shared: a GORM
// chain that has already run a Count carries state into the next call on it.
func clientSearch(query string) *gorm.DB {
	q := database.GetDB().Model(model.Client{})
	if query != "" {
		// LIKE reads % and _ as wildcards, so an unescaped search for
		// "user_01" would also match "userX01" and read as a broken search.
		like := "%" + likeEscape(query) + "%"
		q = q.Where(
			"name LIKE ? ESCAPE '\\' OR `desc` LIKE ? ESCAPE '\\' OR remark LIKE ? ESCAPE '\\' OR `group` LIKE ? ESCAPE '\\'",
			like, like, like, like)
	}
	return q
}

// buttonGrid packs picker buttons into rows.
//
// Three across while the list is short, two once it is long enough that names
// start crowding each other -- the same rule 3x-ui uses, and for the same
// reason: a full page of one-button rows is a screen of scrolling to reach the
// last name, and client names are short enough to sit two or three abreast.
func buttonGrid(buttons []models.InlineKeyboardButton) [][]models.InlineKeyboardButton {
	cols := 3
	if len(buttons) >= 6 {
		cols = 2
	}
	rows := make([][]models.InlineKeyboardButton, 0, (len(buttons)+cols-1)/cols)
	for i := 0; i < len(buttons); i += cols {
		end := i + cols
		if end > len(buttons) {
			end = len(buttons)
		}
		rows = append(rows, buttons[i:end])
	}
	return rows
}

// pickDescLimit bounds the description on a picker button. It is free text, and
// two or three buttons share a row; the list above the buttons carries it whole.
const pickDescLimit = 12

func pickLabel(c model.Client) string {
	return notify.ShortClientLabel(c.Name, c.Desc, pickDescLimit)
}

// clientPagePayload encodes one page button. The search term goes last because
// it is the only part that may contain the separator.
func clientPagePayload(query string, offset int) string {
	return "clients|" + strconv.Itoa(offset) + "|" + query
}

// likeEscape neutralises the LIKE wildcards in a search term the operator
// typed. The backslash goes first, or escaping the wildcards re-introduces it.
func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func sendClientCard(ctx context.Context, b *bot.Bot, chatID int64, name string) {
	c, err := findClient(name)
	if err != nil {
		reply(ctx, b, chatID, err.Error(), mainMenu())
		return
	}
	toggle := t("btn.disable", nil)
	if !c.Enable {
		toggle = t("btn.enable", nil)
	}
	markup := &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{
		{
			{Text: toggle, CallbackData: payloadPrefix + payloads.put("toggle|"+c.Name)},
			{Text: t("btn.reset", nil), CallbackData: payloadPrefix + payloads.put("reset|"+c.Name)},
		},
		{
			{Text: t("btn.links", nil), CallbackData: payloadPrefix + payloads.put("links|"+c.Name)},
			{Text: bindLabel(c.TgId), CallbackData: payloadPrefix + payloads.put("bind|"+c.Name)},
		},
		{{Text: t("btn.back", nil), CallbackData: staticPrefix + "clients"}},
	}}
	reply(ctx, b, chatID, clientDetail(*c), markup)
}

func clientLine(c model.Client) string {
	return notify.ClientLabel(c.Name, c.Desc) + clientState(c)
}

func clientState(c model.Client) string {
	state := t("client.on", nil)
	if !c.Enable {
		state = t("client.off", nil)
	}
	quota := t("client.unlimited", nil)
	if c.Volume > 0 {
		quota = humanBytes(c.Up+c.Down) + "/" + humanBytes(c.Volume)
	}
	return " [" + state + "] " + quota
}

// clientDetail heads the card with the bare name: the description already has
// a line of its own below, unfolded.
func clientDetail(c model.Client) string {
	var b strings.Builder
	b.WriteString(c.Name + clientState(c))
	if c.Expiry > 0 {
		b.WriteString("\n" + t("client.expires", p("when", timeText(c.Expiry))))
	} else {
		b.WriteString("\n" + t("client.never", nil))
	}
	b.WriteString("\n" + t("client.upDown", p("up", humanBytes(c.Up), "down", humanBytes(c.Down))))
	if c.Group != "" {
		b.WriteString("\n" + t("client.group", p("group", c.Group)))
	}
	if c.TgId != 0 {
		b.WriteString("\n" + t("client.telegram", p("id", strconv.FormatInt(c.TgId, 10))))
	}
	if c.Desc != "" {
		b.WriteString("\n" + t("client.desc", p("desc", c.Desc)))
	}
	return b.String()
}

// humanBytes is notify's, not a second copy: the operator reads a client card
// from here and an expiry alert about that same client from there, and the two
// must not disagree about the figure.
func humanBytes(b int64) string { return notify.HumanBytes(b) }

func timeText(unix int64) string {
	return time.Unix(unix, 0).Format("2006-01-02 15:04")
}

func bindLabel(tgID int64) string {
	if tgID == 0 {
		return t("btn.bind", nil)
	}
	return t("btn.rebind", nil)
}
