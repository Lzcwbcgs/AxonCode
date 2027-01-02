package app

import (
	"context"
	"errors"
	"os"
	"strings"

	"axoncode/agent"
	"axoncode/runner"
)

func Execute(ctx context.Context, cfg agent.ModelConfig, prompt string, write func(string)) error {
	wd, err := initSandbox()
	if err != nil {
		return err
	}
	defer closeTools()
	home, _ := os.UserHomeDir()

	_, skillCatalog := prepareTools(wd, home, cfg)
	svc := New(runner.Request{Models: cfg, Mode: agent.AgentMode_Auto, Workspace: wd, SkillCatalog: skillCatalog}, false, false)
	defer svc.Close()
	sub := svc.subscribe(true)
	defer sub.Close()
	in := Input{Text: prompt}
	if strings.HasPrefix(prompt, "/goal ") {
		in, err = ParseGoal(prompt)
		if err != nil {
			return err
		}
	}
	var buf strings.Builder
	if _, err := svc.Send(ctx, in); err != nil {
		return err
	}
	for {
		u, ok := sub.Next()
		if !ok {
			return context.Canceled
		}
		if u.Kind == "resync" {
			return errors.New("输出消费过慢，事件队列已溢出")
		}
		switch msg := u.Event.Message.(type) {
		case agent.TokenMsg:
			if in.Required != "" {
				buf.WriteString(string(msg))
			} else {
				write(string(msg))
			}
		case agent.StreamErrMsg:
			if u.Retrying {
				buf.Reset()
				continue
			}
			return msg.Err
		case agent.StreamDoneMsg:
			if buf.Len() > 0 {
				write(buf.String())
			}
			return nil
		}
	}
}
