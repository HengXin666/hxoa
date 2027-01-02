package cloudagent

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// A dispatched agent whose turn stops at an error, or ends claiming it lacks
// a permission, a token or a human, gets a poteto-mode correction in the same
// session instead of having that settle as its answer: at most Max per
// followed message. Still giving up after the last one settles the reply with
// Blocked set, a real blocker for the dispatcher.

// DefaultCorrections is how many corrections a followed message gets by default.
const DefaultCorrections = 2

// CorrectRules is the "correct" part of the config; nil or empty lists are the defaults.
type CorrectRules struct {
	Max    *int     `json:"max,omitempty"`    // corrections per dispatch; nil default 2, 0 off
	Claims []string `json:"claims,omitempty"` // regexps: claims of no permission / needs token / needs a human; stuck on their own
	GiveUp []string `json:"giveup,omitempty"` // regexps: giving up / stopping; stuck only with error evidence
	Errors []string `json:"errors,omitempty"` // regexps: error evidence in the reply text
}

var (
	defaultClaims = []string{
		`没(有)?权限`, `权限不(够|足)`, `无权`, `需要.{0,10}(令牌|token|授权|权限|密钥|凭据|登录)`, `要一把`,
		`请.{0,8}(授权|开通|给我.{0,6}(令牌|权限))`, `(只能|需要|得|要)(你|主人|人工|用户|管理员).{0,8}(来|操作|处理|手动|清|点|执行)`,
		`permission denied`, `not authorized`, `(need|require)s? (a |an |the )?(token|permission|access|credential)`, `ask (the )?(owner|admin|user)`,
	}
	defaultGiveUp = []string{
		`放弃`, `停(下|在|了)`, `先不(做|动)了?`, `无法继续`, `没法继续`, `做不了`, `清不了`, `没动`, `卡(住|在)`, `交回`,
		`gave up`, `giving up`, `cannot proceed`, `can't proceed`, `unable to (continue|proceed)`, `blocked`,
	}
	defaultErrors = []string{
		`\b(401|403|404|5\d\d)\b`, `denied`, `unauthorized`, `forbidden`, `报错`, `失败`, `错误`, `拒绝`, `无效`,
		`not found`, `error`, `timeout`, `超时`, `连不上`,
	}
)

// compiledRules is CorrectRules ready to judge with; bad regexps are left out.
type compiledRules struct {
	max                    int
	claims, giveup, errors []*regexp.Regexp
}

func compileRules(c *CorrectRules) compiledRules {
	var r CorrectRules
	if c != nil {
		r = *c
	}
	out := compiledRules{max: DefaultCorrections}
	if r.Max != nil {
		out.max = max(*r.Max, 0)
	}
	list := func(got, def []string) []*regexp.Regexp {
		if len(got) == 0 {
			got = def
		}
		var res []*regexp.Regexp
		for _, s := range got {
			if re, err := regexp.Compile("(?i)" + s); err == nil && s != "" {
				res = append(res, re)
			}
		}
		return res
	}
	out.claims, out.giveup, out.errors = list(r.Claims, defaultClaims), list(r.GiveUp, defaultGiveUp), list(r.Errors, defaultErrors)
	return out
}

// correctRules is the compiled "correct" config, compiled again only when it changed.
func (s *Store) correctRules() compiledRules {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.correctC == nil || s.correctOf != s.cfg.Correct {
		c := compileRules(s.cfg.Correct)
		s.correctC, s.correctOf = &c, s.cfg.Correct
	}
	return *s.correctC
}

// Verdict is whether a finished turn stopped at an error.
type Verdict struct {
	Stuck  bool
	Why    string  // claim or giveup
	Phrase string  // the words of the reply that matched
	Errs   []opRec // the turn's failing tail of hxoa calls, newest first
	at     int     // where Phrase starts in the reply (bytes)
}

// judge tells a turn that stopped at an error from one that finished; ops
// are the agent's hxoa calls during the turn, oldest first.
func judge(reply string, ops []opRec, r compiledRules) Verdict {
	var v Verdict
	for i := len(ops) - 1; i >= 0 && ops[i].Err != ""; i-- {
		v.Errs = append(v.Errs, ops[i])
	}
	first := func(list []*regexp.Regexp) (string, int) {
		for _, re := range list {
			for _, loc := range re.FindAllStringIndex(reply, -1) {
				if !negated(reply[:loc[0]]) {
					return reply[loc[0]:loc[1]], loc[0]
				}
			}
		}
		return "", -1
	}
	if p, at := first(r.claims); at >= 0 {
		v.Stuck, v.Why, v.Phrase, v.at = true, "claim", p, at
		return v
	}
	if p, at := first(r.giveup); at >= 0 {
		if _, e := first(r.errors); len(v.Errs) > 0 || e >= 0 {
			v.Stuck, v.Why, v.Phrase, v.at = true, "giveup", p, at
		}
	}
	return v
}

// negated reports a phrase that follows a negation (不需要令牌, 无需授权):
// RE2 has no lookbehind, so the words before a match are checked here.
func negated(before string) bool {
	for _, w := range []string{"不", "无", "无需", "不用", "不必", "not ", "no ", "don't ", "doesn't "} {
		if strings.HasSuffix(strings.ToLower(before), w) {
			return true
		}
	}
	return false
}

func (v Verdict) word() string {
	if v.Why == "claim" {
		return "说缺权限或要人"
	}
	return "报错后放弃"
}

// context is up to 120 characters of reply around the matched phrase.
func (v Verdict) context(reply string) string {
	if v.at < 0 || v.at > len(reply) {
		return v.Phrase
	}
	before, after := []rune(reply[:v.at]), []rune(reply[v.at:])
	if len(before) > 40 {
		before = before[len(before)-40:]
	}
	return clip(oneLine(string(before)+string(after)), 120)
}

func (o opRec) line(n int) string { return clip(oneLine(o.Op+": "+o.Err), n) }

// lastErr is the newest failing call, "" when none.
func (v Verdict) lastErr(n int) string {
	if len(v.Errs) == 0 {
		return ""
	}
	return v.Errs[0].line(n)
}

// CorrectionText is the message that sends a turn stopped at an error back to work.
func CorrectionText(v Verdict, reply string) string {
	var b strings.Builder
	b.WriteString("刚才这一回合停在了报错上。报错不是结论, 先别交回, 按 poteto-mode 接着找路:\n")
	b.WriteString("1. 把「没权限 / 要令牌 / 要人来做」当成待验证的前提 (Attack the Premise), 先验证它, 不当结论\n")
	b.WriteString("2. 至少换三条路: 读相关文档与 issue, 看前人怎么做成的 (hxoa -H cat AGENTS.md, 仓库 docs, 相关 issue 与 PR); 找已有的合法身份或工具 (hxoa guide, 本工作区连接, gh, 现成 CLI); 换命令或换接口\n")
	b.WriteString("3. 三条都不通, 再原样贴每条报错和试过的命令, 说清卡在哪一步\n")
	b.WriteString("任务不变, 接着做原来的任务。\n")
	if len(v.Errs) > 0 {
		b.WriteString("\n你最后的报错:\n")
		for i, e := range v.Errs {
			if i == 3 {
				break
			}
			b.WriteString("- " + e.line(200) + "\n")
		}
	}
	if v.Phrase != "" {
		if len(v.Errs) == 0 {
			b.WriteString("\n")
		}
		b.WriteString("你回复里的原话: 「" + v.context(reply) + "」\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// fixing is a correction on its way out; kept so a restart posts it again.
type fixing struct {
	Text string `json:"text"`
	Note string `json:"note"` // the notice's middle: why, the phrase and the last error
}

// verdict judges a finished reply of it; max is its corrections allowed.
func (s *Service) verdict(it item, reply string) (Verdict, int) {
	r := s.Store.correctRules()
	if r.max == 0 {
		return Verdict{}, 0
	}
	var ops []opRec
	s.pend.mu.Lock()
	if l := s.pend.links[it.TokenID]; l != nil && it.TokenID != "" {
		for _, o := range l.Ops {
			if o.At >= it.At {
				ops = append(ops, o)
			}
		}
	}
	s.pend.mu.Unlock()
	return judge(reply, ops, r), r.max
}

// stuck handles a finished reply that stopped at an error: a correction when
// some are left, else a settle as a real blocker. It reports handling it.
func (s *Service) stuck(h *hub, it item, reply string) bool {
	if it.Superseded || it.Correcting {
		return false
	}
	v, n := s.verdict(it, reply)
	if !v.Stuck {
		return false
	}
	if it.Corrections < n {
		note := v.word() + " 「" + clip(oneLine(v.Phrase), 40) + "」"
		if e := v.lastErr(80); e != "" {
			note += "; 最后报错 " + e
		}
		_, changed, _ := s.pend.update(h.g.ID, it.MessageID, func(x *item) bool {
			if x.State != "pending" || x.Correcting {
				return false
			}
			x.Correcting, x.Fix, x.Reply = true, &fixing{Text: CorrectionText(v, reply), Note: note}, clip(reply, 200)
			return true
		})
		if changed {
			go s.postCorrection(h.g.ID, it.MessageID)
		}
		return true
	}
	blocked := oneLine(v.Phrase)
	if e := v.lastErr(120); e != "" {
		blocked += "; 最后报错 " + e
	}
	got, changed, taken := s.pend.update(h.g.ID, it.MessageID, func(x *item) bool {
		if x.State != "pending" {
			return false
		}
		x.State, x.Reply, x.SettledAt = "replied", clip(reply, 200), Now().UnixMilli()
		x.Blocked = clip(blocked, 200)
		return true
	})
	if changed && !taken {
		msg := fmt.Sprintf("云 Agent %s 纠正 %d 次后仍放弃, 作为真阻塞交回 %s (%s): %s", got.who(), got.Corrections, got.MessageID, got.where(), clip(oneLine(reply), 80))
		var tried []string
		for i, e := range v.Errs {
			if i == 3 {
				break
			}
			tried = append(tried, e.line(60))
		}
		if len(tried) > 0 {
			msg += "; 试过: " + strings.Join(tried, ", ")
		}
		msg += fmt.Sprintf("; hxoa cloud reply %s %s 看全文", got.where(), got.MessageID)
		s.notify(got.Tok, msg)
	}
	return true
}

// corrections posts corrections a restart cut short, on each tick.
func (s *Service) corrections() {
	for _, it := range s.pend.pendingOn("", "") {
		if it.Correcting && !s.pend.isPosting("fix "+it.Gateway, it.MessageID) {
			go s.postCorrection(it.Gateway, it.MessageID)
		}
	}
}

// postCorrection sends an item's correction once and follows its reply
// under the original ids. After a restart it posts again without looking
// upstream first: a correction the crash cut short may go out twice.
func (s *Service) postCorrection(gw, mid string) {
	p := s.pend
	key := "fix " + gw + " " + mid
	p.mu.Lock()
	var it item
	for _, x := range p.items {
		if x.Gateway == gw && x.MessageID == mid {
			it = *x
		}
	}
	if !it.Correcting || it.Fix == nil || it.State != "pending" || p.posting[key] {
		p.mu.Unlock()
		return
	}
	p.posting[key] = true
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.posting, key)
		p.mu.Unlock()
	}()
	h, err := s.hubByID(gw)
	if err != nil {
		s.giveUp(it, "网关已删除")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	k := it.key()
	mark, done := h.mark(k)
	got, err := h.client().PostProject(ctx, it.Account, it.Session, it.Fix.Text)
	done()
	if err == nil && canon(got.messageID) == "" {
		err = fmt.Errorf("云端没有返回 message_id")
	}
	if err != nil {
		err = upstreamErr(err, it.Account, "发纠正消息")
		st, changed, _ := p.update(gw, mid, func(x *item) bool {
			if x.State != "pending" {
				return false
			}
			x.Correcting, x.Fix = false, nil
			x.State, x.SettledAt = "replied", Now().UnixMilli()
			x.Blocked = clip(oneLine("纠正发不出去: "+Redact(err.Error())), 200)
			return true
		})
		if changed {
			s.notify(st.Tok, settledNotice(st)+"; "+st.Blocked)
		}
		return
	}
	id := canon(got.messageID)
	h.sent(k, id, it.Fix.Text, mark)
	now := Now()
	st, changed, _ := p.update(gw, mid, func(x *item) bool {
		if !x.Correcting || x.State != "pending" {
			return false
		}
		x.Was = append(x.Was, x.MessageID)
		x.MessageID = id
		x.Corrections++
		x.Correcting, x.Fix = false, nil
		x.At, x.checked, x.quiet = now.UnixMilli(), now, false
		return true
	})
	if !changed {
		return
	}
	if st.TokenID != "" {
		s.progress(st.TokenID, func(l *link) { l.Progress.Corrections++ })
	}
	n := s.Store.correctRules().max
	s.notify(st.Tok, fmt.Sprintf("云 Agent %s (%s) 遇错即停, 已自动纠正 (第 %d/%d 次): %s; 它接着做, hxoa cloud status %s 看进度", st.who(), st.where(), st.Corrections, max(n, st.Corrections), it.Fix.Note, st.where()))
	s.settle(h, k)
}

func firstWas(was []string) string {
	if len(was) == 0 {
		return ""
	}
	return was[0]
}
