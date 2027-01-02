package main

import (
	"reflect"
	"testing"
)

func TestConfigUserIDs(t *testing.T) {
	c := Config{Users: " 10001, 10002，10001\n999\t"}
	got := c.UserIDs()
	want := []string{"10001", "10002", "999"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("UserIDs = %v, want %v", got, want)
	}
}

func TestNormalizeConfigDays(t *testing.T) {
	for _, in := range []int{0, -3} {
		if got := normalizeConfig(Config{Days: in}).Days; got != defaultDays {
			t.Fatalf("days=%d 应回退为默认 %d，实际 %d", in, defaultDays, got)
		}
	}
	if got := normalizeConfig(Config{Days: 30}).Days; got != 30 {
		t.Fatalf("合法 days 不应被修改，实际 %d", got)
	}
	if got := normalizeConfig(Config{Days: 9999}).Days; got != 3650 {
		t.Fatalf("过大 days 应限制为 3650，实际 %d", got)
	}
}

func TestValidateCronExpr(t *testing.T) {
	valid := []string{"", "*/30 * * * *", "0 8 * * *", "15,45 9-18 1-31 1,6,12 0-7", "*/15 * * * 1-5", "0 9 * * MON-FRI"}
	for _, expr := range valid {
		if err := ValidateCronExpr(expr); err != nil {
			t.Errorf("合法 Cron %q 被拒: %v", expr, err)
		}
	}
	invalid := []string{"*/30 * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "*/0 * * * *", "*/60 * * * *"}
	for _, expr := range invalid {
		if err := ValidateCronExpr(expr); err == nil {
			t.Errorf("非法 Cron %q 应被拒", expr)
		}
	}
}

func TestMergeConfigFromMap(t *testing.T) {
	base := DefaultConfig()
	next := mergeConfigFromMap(base, map[string]any{
		"enabled":   true,
		"notify":    false,
		"onlyonce":  true,
		"cron":      " 0 9 * * * ",
		"days":      float64(15),
		"users":     " 123,456 ",
		"clear":     true,
		"use_proxy": true,
	})
	if !next.Enabled || next.Notify || !next.OnlyOnce || !next.Clear || !next.UseProxy {
		t.Fatalf("布尔配置合并异常: %+v", next)
	}
	if next.Cron != "0 9 * * *" || next.Days != 15 || next.Users != "123,456" {
		t.Fatalf("基础配置合并异常: %+v", next)
	}
}
