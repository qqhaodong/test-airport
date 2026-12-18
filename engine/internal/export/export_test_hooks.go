package export

// 测试支持钩子：仅用于故障注入测试，不应在生产代码中使用。
//
// 警告：这些是包级全局变量，不是并发安全的。
// 测试必须串行执行（不使用 t.Parallel()），并在 defer 中立即清理（设置为 nil）。
//
// 这些钩子允许测试真实触发 Write/Sync/Close/Remove 等故障，验证错误处理和清理逻辑。
// 生产代码中这些钩子应始终为 nil。
//
// 使用限制：
// 1. 全局共享：不是线程安全的，测试必须串行执行
// 2. 钩子调用时机：
//   - testBeforeWriteHook：在 WriteString 前调用
//   - testBeforeSyncHook：在 Sync 前调用
//   - testBeforeCloseHook：在 Close 前调用（包括生产路径和测试路径）
//   - testRemoveHook：替代 os.Remove，用于 defer 清理
//
// 3. 每个测试必须在 defer 中清理钩子
var (
	testBeforeWriteHook func() error       // 在 WriteString 前调用
	testBeforeSyncHook  func() error       // 在 Sync 前调用
	testBeforeCloseHook func() error       // 在 Close 前调用
	testRemoveHook      func(string) error // 替代 os.Remove
)
