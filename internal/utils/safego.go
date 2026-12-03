package utils

import (
	"log"
	"runtime/debug"
)

// SafeGo 在新协程里运行 fn，panic 时只记录日志和调用栈，不让整个进程退出。
// gin 的 Recovery 只保护处理请求的协程，自己开的协程里一次 panic 就会让服务重启、丢掉内存里的缓存和限流计数
func SafeGo(name string, fn func()) {
	go func() {
		defer RecoverPanic(name)
		fn()
	}()
}

// RecoverPanic 用在 defer 里，吞掉 panic 并记录日志。常驻循环在每一轮里 defer 它，单轮出错不会让循环退出
func RecoverPanic(name string) {
	if r := recover(); r != nil {
		log.Printf("[panic] %s: %v\n%s", name, r, debug.Stack())
	}
}
