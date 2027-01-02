package main

import (
	"fmt"

	"github.com/HengXin666/hxoa/internal/proto"
)

// reconnect re-sends a session's connection prompt; an agent means its
// newest session with a token hxoad minted, which hxoad picks.
func (cc *cloudCmd) reconnect() error {
	if len(cc.f.pos) != 1 {
		return usage("cloud reconnect <账号>/<会话>|<Agent> [-g 网关] [--json]")
	}
	t, err := parseCloudTarget(cc.f.pos[0])
	if err != nil {
		return err
	}
	req := proto.CloudReconnectReq{Gateway: cc.gw, Agent: t.agent, Account: t.account, Session: t.session}
	var r proto.CloudReconnected
	if done, err := cc.do("POST", "/v1/cloud/reconnect", nil, req, &r); done || err != nil {
		return err
	}
	fmt.Println(r.Account + "/" + r.Session + ": " + r.Line())
	return nil
}

// forget settles one of this token's followed messages by hand.
func (cc *cloudCmd) forget() error {
	if len(cc.f.pos) != 1 {
		return usage("cloud forget <message_id> [--json]")
	}
	var it proto.CloudItem
	if done, err := cc.do("POST", "/v1/cloud/forget", nil, proto.CloudForgetReq{MessageID: cc.f.pos[0]}, &it); done || err != nil {
		return err
	}
	if it.SettledBy != proto.SettledForgotten {
		fmt.Printf("%s 已经结清 (%s), 没有改\n", it.MessageID, firstNonEmpty(it.SettledLine(), it.State))
		return nil
	}
	fmt.Printf("%s (%s/%s) 不再等回复\n", it.MessageID, it.Account, it.Session)
	return nil
}
