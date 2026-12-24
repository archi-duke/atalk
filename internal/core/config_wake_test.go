package core

import "testing"

func TestWakePermissionModeConfig(t *testing.T) {
	c := newEnv(t).core()
	cfg, _ := c.GetConfig()
	cfg.WakePermissionMode = "bypassPermissions"
	if _, err := c.SetConfig(cfg); err != nil {
		t.Fatal(err)
	}
	cfg.WakePermissionMode = "yolo"
	if _, err := c.SetConfig(cfg); err == nil {
		t.Fatal("잘못된 모드가 통과함")
	}
}
