package subscription

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sync"
	"time"
)

// 阶段 A：系统代理解析能力通道——Go 侧客户端（设计 §5.2）。
//
// 通道只传输代理解析请求/结果：请求含协议版本、请求 ID、目标 URL、截止时间；
// 响应含候选列表或结构化错误。不提供任意命令、任意文件访问或通用网络转发。
// 帧为 newline-delimited JSON，单帧 ≤32 KiB，在途 ≤16，单次解析预算 2 秒
// 且受下载总期限约束。EOF / 引擎退出必须使在途请求结束；迟到响应不交付。

const (
	// ProxyBridgeVersion 是通道协议版本（不兼容时双方拒绝握手后的帧）。
	ProxyBridgeVersion = 1
	// proxyBridgeMaxFrame 是单帧上限（32 KiB）。
	proxyBridgeMaxFrame = 32 << 10
	// proxyBridgeMaxInFlight 是在途请求上限（避免反复超时累积后台请求）。
	proxyBridgeMaxInFlight = 16
	// ProxyResolveBudget 是单次代理解析预算。
	ProxyResolveBudget = 2 * time.Second
)

// proxyResolveRequest 是 Go → Electron 的解析请求帧。
type proxyResolveRequest struct {
	V        int    `json:"v"`
	ID       string `json:"id"`
	URL      string `json:"url"`
	Deadline string `json:"deadline,omitempty"`
}

// proxyResolveResponse 是 Electron → Go 的解析响应帧。
type proxyResolveResponse struct {
	V          int              `json:"v"`
	ID         string           `json:"id"`
	Candidates []ProxyCandidate `json:"candidates,omitempty"`
	Error      string           `json:"error,omitempty"`
}

// frameReader / frameWriter 由装配层提供（生产为继承管道 fd 3/4，
// 测试为内存管道）。写入方必须独立加锁。
type frameReader interface {
	ReadFrame() ([]byte, error)
}

type frameWriter interface {
	WriteFrame([]byte) error
}

// PipeProxyResolver 是基于帧管道的代理解析器：实现 ProxyResolver。
type PipeProxyResolver struct {
	reader frameReader
	writer frameWriter
	now    func() time.Time

	mu      sync.Mutex
	pending map[string]chan proxyResolveResponse
	nextID  int
	closed  bool
}

// NewPipeProxyResolver 用给定的帧读写端构造解析器。
func NewPipeProxyResolver(reader frameReader, writer frameWriter) *PipeProxyResolver {
	return &PipeProxyResolver{
		reader:  reader,
		writer:  writer,
		now:     time.Now,
		pending: map[string]chan proxyResolveResponse{},
	}
}

// ResolveProxy 实现 ProxyResolver：写请求帧、等配对响应。
// EOF/关闭/超时/在途超限都返回错误——调用方（下载器）把它映射成
// SUB_NETWORK_CAPABILITY_UNAVAILABLE，不静默降级。
func (p *PipeProxyResolver) ResolveProxy(ctx context.Context, target *url.URL) ([]ProxyCandidate, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, errors.New("代理解析通道已关闭")
	}
	if len(p.pending) >= proxyBridgeMaxInFlight {
		p.mu.Unlock()
		return nil, fmt.Errorf("代理解析在途请求已达上限 %d", proxyBridgeMaxInFlight)
	}
	p.nextID++
	id := fmt.Sprintf("r%d-%d", p.now().UnixNano(), p.nextID)
	frame, err := json.Marshal(proxyResolveRequest{
		V:        ProxyBridgeVersion,
		ID:       id,
		URL:      target.String(),
		Deadline: time.Now().Add(ProxyResolveBudget).Format(time.RFC3339Nano),
	})
	if err != nil {
		p.mu.Unlock()
		return nil, err
	}
	if len(frame) > proxyBridgeMaxFrame {
		p.mu.Unlock()
		return nil, errors.New("代理解析请求帧超过 32 KiB 上限")
	}
	if err := p.writer.WriteFrame(frame); err != nil {
		p.mu.Unlock()
		return nil, err
	}
	// 读循环常驻（EnsureReader）：响应按 id 配对；先注册 pending 再启动读取。
	ch := make(chan proxyResolveResponse, 1)
	p.pending[id] = ch
	p.mu.Unlock()

	budget, cancel := context.WithTimeout(ctx, ProxyResolveBudget)
	defer cancel()
	select {
	case response, ok := <-ch:
		if !ok {
			return nil, errors.New("代理解析通道已关闭")
		}
		if response.Error != "" {
			return nil, errors.New(response.Error)
		}
		return response.Candidates, nil
	case <-budget.Done():
		// 超时只取消**等待**：底层 resolveProxy 调用没有取消能力，仍在运行——
		// pending 条目保持占用在途上限，直到底层 Promise settle（响应帧到达，
		// 见 ensureReader 的 expired 分支）或所属进程退出（EOF 全部释放）。
		// 这防止反复超时累积后台请求占满通道（设计 §5.2）。
		return nil, errors.New("代理解析超时")
	}
}

// ensureReader 启动常驻读循环（每个解析器一个）。
func (p *PipeProxyResolver) ensureReader() {
	go func() {
		for {
			frame, err := p.reader.ReadFrame()
			if err != nil {
				// EOF/读失败：所有在途请求结束（通道死亡不重试）。
				p.mu.Lock()
				p.closed = true
				for id, ch := range p.pending {
					close(ch)
					delete(p.pending, id)
				}
				p.mu.Unlock()
				return
			}
			if len(frame) > proxyBridgeMaxFrame {
				continue // 超限帧丢弃，不当作致命错误
			}
			var response proxyResolveResponse
			if json.Unmarshal(frame, &response) != nil || response.ID == "" {
				continue
			}
			if response.V != ProxyBridgeVersion {
				continue
			}
			p.mu.Lock()
			ch, ok := p.pending[response.ID]
			if ok {
				// 无论等待方是否已超时，响应到达 = 底层 Promise settle：
				// 计数在此刻释放。已超时的等待方不再接收交付。
				delete(p.pending, response.ID)
			}
			p.mu.Unlock()
			// 迟到（等待方已超时）的响应：通道已释放，不交付任何调用方。
			if !ok {
				continue
			}
			// ch 是容量 1 的缓冲通道：等待方仍在 select 等待时立即送达；
			// 若等待方恰好刚返回（罕见竞态），缓冲保证写不阻塞。
			select {
			case ch <- response:
			default:
			}
		}
	}()
}

// Start 启动读循环（装配时调用一次）。
func (p *PipeProxyResolver) Start() { p.ensureReader() }

// NewFDProxyResolver 从继承文件描述符构造代理解析桥（Electron 托管启动）：
// fd 3 = Go→Electron 请求流（写），fd 4 = Electron→Go 响应流（读）——
// 与 engine.ts spawn stdio 扩展的管道一一对应。
//
// 描述符缺失或不可用时装配期即报错：调用方（main.go）保持 ProxyResolver=nil，
// system 模式显式不可用，不静默直连。
func NewFDProxyResolver() (*PipeProxyResolver, error) {
	requestFD := os.NewFile(3, "proxy-bridge-request")
	responseFD := os.NewFile(4, "proxy-bridge-response")
	if err := probeInheritedFD(requestFD, "请求"); err != nil {
		return nil, err
	}
	if err := probeInheritedFD(responseFD, "响应"); err != nil {
		return nil, err
	}
	resolver := NewPipeProxyResolver(
		&LineFrameCodec{Reader: bufio.NewReader(responseFD)},
		&LineFrameCodec{Writer: bufio.NewWriter(requestFD)},
	)
	return resolver, nil
}

// probeInheritedFD 探测继承描述符是否真的可用。
//
// os.NewFile 不做任何系统调用：fd 3/4 在内核里不存在（未继承 / 桥未开启）时它
// 仍返回非 nil 句柄，失败要到首次读写才以 EBADF 暴露。这里先 fstat 一次，把
// 「描述符无效」提前到装配期，让 main.go 的告警分支真正可达。
func probeInheritedFD(file *os.File, stream string) error {
	if file == nil {
		return fmt.Errorf("代理解析桥%s描述符缺失（需要 fd 3/4）", stream)
	}
	if _, err := file.Stat(); err != nil {
		return fmt.Errorf("代理解析桥%s描述符不可用: %w", stream, err)
	}
	return nil
}

// NewLineFrameCodec 把 newline-delimited JSON 的读写端适配成帧接口。
type LineFrameCodec struct {
	Reader *bufio.Reader
	Writer *bufio.Writer
	mu     sync.Mutex
}

// ReadFrame 读一行作为一帧。
func (c *LineFrameCodec) ReadFrame() ([]byte, error) {
	line, err := c.Reader.ReadBytes('\n')
	if err != nil {
		return nil, err
	}
	return line[:len(line)-1], nil // 去掉换行符
}

// WriteFrame 写一行帧（附加换行并立即 flush）。
func (c *LineFrameCodec) WriteFrame(frame []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.Writer.Write(append(frame, '\n')); err != nil {
		return err
	}
	return c.Writer.Flush()
}
