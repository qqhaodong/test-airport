package kernel

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
)

// Task 161（kernel-first-use-hardening）：首次使用且内核二进制缺失时，
// 并发 EnsureBinary 必须按「规范化二进制路径 + 资产身份」串行化下载与安装
// （singleflight），禁止并发写同一个固定 .tmp；等待者在安装结束后**重新验证**
// 再使用已安装内核；失败/取消必须释放协调状态，允许后续安全重试，且不留
// 损坏的目标文件。
//
// 为什么是包级 registry 而不是 Manager 实例字段：装配层可能为同一内核路径
// 创建多个 Manager（不同任务批次），竞态存在于「进程内所有指向同一路径的
// 安装」之间，所以协调键按路径/资产身份全局唯一，而不是按实例。

// installCall 代表一次正在进行的安装：等待者阻塞在 done 上，
// err 在 close(done) 之前写入（close 即发布，读取方无需再加锁）。
type installCall struct {
	done chan struct{}
	err  error
}

var (
	installMu    sync.Mutex
	installCalls = map[string]*installCall{}
)

// installKey 是协调键：规范化二进制路径 + 平台 + 资产名 + 锁内压缩资产摘要。
// 同一路径不同资产（例如版本升级换锁）不会互相吞掉安装机会。
func installKey(binaryPath, goos, goarch string, lock Lock) string {
	asset, err := lock.Asset(goos, goarch)
	if err != nil {
		// 锁缺当前平台资产时 EnsureBinary 自己会拒绝安装；这里退化成
		// 「路径+平台」键，保证协调表仍然一致（不会出现空键冲突）。
		return strings.Join([]string{filepath.Clean(binaryPath), goos + "/" + goarch, "-", "-"}, "|")
	}
	return strings.Join([]string{
		filepath.Clean(binaryPath),
		goos + "/" + goarch,
		asset.Name,
		asset.SHA256,
	}, "|")
}

// coordinateInstall 保证同一协调键上**只有一个执行者**运行 install：
//   - 第一个到达者执行 install，其余等待；
//   - 等待者在安装结束后拿到结果：成功 → 调用方回环重新验证文件；
//     失败 → 等待者共享同一个失败结论（不各自重试下载）；
//   - install 失败或 ctx 取消都会删除协调条目（defer），后续调用是安全重试；
//   - 安装成功后条目同样删除：下一次 EnsureBinary 会先 stat 命中已安装文件，
//     不会重复安装，registry 也不会随历史路径泄漏。
func coordinateInstall(ctx context.Context, key string, install func(context.Context) error) error {
	installMu.Lock()
	if call, ok := installCalls[key]; ok {
		installMu.Unlock()
		select {
		case <-call.done:
			if call.err != nil {
				return call.err
			}
			// 安装者成功：等待者返回后由调用方重新验证已安装文件。
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	call := &installCall{done: make(chan struct{})}
	installCalls[key] = call
	installMu.Unlock()

	// 先关闭 done（发布结论）再删条目：等待者醒来即可读到 call.err；
	// 条目删除后新的调用者可以立即成为下一个安装者（失败重试路径）。
	defer func() {
		close(call.done)
		installMu.Lock()
		delete(installCalls, key)
		installMu.Unlock()
	}()

	call.err = install(ctx)
	return call.err
}

// testingInstallCallsEmpty 供测试断言协调状态不泄漏（仅测试使用）。
func testingInstallCallsEmpty() bool {
	installMu.Lock()
	defer installMu.Unlock()
	return len(installCalls) == 0
}
