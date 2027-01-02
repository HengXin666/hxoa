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
