package utils

import "testing"

// RecoverPanic 吞掉 panic；没吞掉的话这个测试会直接崩溃
func TestRecoverPanic(t *testing.T) {
	recovered := func() (ok bool) {
		defer func() { ok = recover() == nil }()
		func() {
			defer RecoverPanic("测试")
			var m map[string]int
			m["x"] = 1 // nil map 写入会 panic
		}()
		return
	}()
	if !recovered {
		t.Fatal("panic 没有被 RecoverPanic 吞掉")
	}
}
