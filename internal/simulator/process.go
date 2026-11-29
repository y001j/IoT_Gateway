package simulator

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const ChildFlag = "--internal-southbound-simulator"
const readyMessage = "simulator-ready"

// RunChild 只运行指定的本地模拟端点。父进程关闭管道或退出时释放端口。
func RunChild(ctx context.Context, protocol, addr string, parent io.Reader, status io.Writer) error {
	_, ok := FindPreset(protocol)
	if !ok {
		return fmt.Errorf("未知模拟协议 %q", protocol)
	}
	host, port, err := net.SplitHostPort(addr)
	n, portErr := strconv.Atoi(port)
	if err != nil || host != "127.0.0.1" || portErr != nil || n < 1 || n > 65535 {
		return errors.New("模拟器子进程只能监听本机有效端口")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		_, _ = io.Copy(io.Discard, parent)
		cancel()
	}()
	return Serve(ctx, protocol, addr, time.Second, func() {
		if _, err := fmt.Fprintln(status, readyMessage); err != nil {
			cancel()
		}
	})
}

// Process 是由本次网关创建的子进程，不会接管已有的监听器。
type Process struct {
	cmd     *exec.Cmd
	parent  io.WriteCloser
	done    chan struct{}
	exitErr error // 只在 done 关闭后读取
}

func StartProcess(ctx context.Context, protocol, addr string) (*Process, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return startProcess(ctx, executable, protocol, addr)
}

func startProcess(ctx context.Context, executable, protocol, addr string) (*Process, error) {
	if _, ok := FindPreset(protocol); !ok {
		return nil, fmt.Errorf("未知模拟协议 %q", protocol)
	}
	cmd := exec.Command(executable, ChildFlag, protocol, addr) // #nosec G204 -- 执行当前网关二进制，参数由网关限定为协议枚举和回环端口
	cmd.WaitDelay = time.Second
	parent, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	// 由父进程先读取就绪握手，再 Wait。显式管道避免 Wait 在最后一行被读取前关闭它。
	reader, writer, err := os.Pipe()
	if err != nil {
		_ = parent.Close()
		return nil, err
	}
	cmd.Stdout, cmd.Stderr = writer, writer
	if err := cmd.Start(); err != nil {
		_ = reader.Close()
		_ = writer.Close()
		_ = parent.Close()
		return nil, err
	}
	_ = writer.Close()
	p := &Process{cmd: cmd, parent: parent, done: make(chan struct{})}
	ready := make(chan struct{})
	go func() {
		scan := bufio.NewScanner(reader)
		var lastLine string
		announced := false
		for scan.Scan() {
			line := scan.Text()
			if line == readyMessage && !announced {
				announced = true
				close(ready)
			} else if line != "" {
				lastLine = line
			}
		}
		_ = reader.Close()
		if err := cmd.Wait(); err != nil {
			p.exitErr = fmt.Errorf("%w: %s", err, strings.TrimSpace(lastLine))
		}
		close(p.done)
	}()

	timer := time.NewTimer(8 * time.Second)
	defer timer.Stop()
	select {
	case <-ready:
		return p, nil
	case <-p.done:
		if p.exitErr == nil {
			return nil, errors.New("模拟器就绪前退出")
		}
		return nil, p.exitErr
	case <-ctx.Done():
		_ = p.Stop()
		return nil, ctx.Err()
	case <-timer.C:
		_ = p.Stop()
		return nil, errors.New("等待模拟器就绪超时")
	}
}

func (p *Process) Done() <-chan struct{} { return p.done }
func (p *Process) Err() error            { return p.exitErr } // 调用方先等待 Done

func (p *Process) Stop() error {
	_ = p.parent.Close()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-p.done:
		return nil
	case <-timer.C:
		err := p.cmd.Process.Kill()
		if err != nil && !errors.Is(err, os.ErrProcessDone) {
			return err
		}
		<-p.done
		return nil
	}
}
