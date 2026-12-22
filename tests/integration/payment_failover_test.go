//go:build integration && stream_smoke

package integration

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

type flinkCluster struct {
	root, cp, rest string
	ctx            context.Context
}

func runFlinkFailover(t *testing.T, ctx context.Context, root, cp, kafka string) {
	t.Helper()
	c := flinkCluster{root: root, cp: cp, ctx: ctx}
	c.configure(t)
	c.start(t, "manager", "org.apache.flink.runtime.entrypoint.StandaloneSessionClusterEntrypoint", "--configDir", root)
	c.waitReady(t)
	first := c.startWorker(t, "worker1")
	jar := filepath.Join(root, "job.jar")
	classes, err := filepath.Glob(filepath.Join(root, "Payment*.class"))
	requireDirectorySQL(t, err)
	args := []string{"cf", jar}
	for _, file := range classes {
		args = append(args, "-C", root, filepath.Base(file))
	}
	runStreamTool(t, exec.CommandContext(ctx, "jar", args...))
	job := c.start(t, "client", "PaymentRecovery", kafka, filepath.Join(root, "snapshots.csv"), c.rest, jar)
	c.checkWorker(t, "ready", first.Process.Pid)
	requireDirectorySQL(t, first.Process.Kill())
	_ = first.Wait()
	second := c.startWorker(t, "worker2")
	c.checkWorker(t, "restored", second.Process.Pid)
	if first.Process.Pid == second.Process.Pid {
		t.Fatal("expected a new TaskManager")
	}
	t.Logf("checkpoint on TaskManager %d restored on %d", first.Process.Pid, second.Process.Pid)
	requireDirectorySQL(t, job.Wait())
}

func (c flinkCluster) startWorker(t *testing.T, label string) *exec.Cmd {
	t.Helper()
	scratch := filepath.Join(c.root, label)
	requireDirectorySQL(t, os.Mkdir(scratch, 0700))
	return c.start(t, label, "org.apache.flink.runtime.taskexecutor.TaskManagerRunner",
		"--configDir", c.root, "-Dtaskmanager.resource-id="+label, "-Dio.tmp.dirs="+filepath.ToSlash(scratch))
}

func (c flinkCluster) start(t *testing.T, label, main string, args ...string) *exec.Cmd {
	t.Helper()
	out, err := os.Create(filepath.Join(c.root, label+".log"))
	requireDirectorySQL(t, err)
	defer out.Close()
	jvm := []string{"-Xmx512m", "-XX:ActiveProcessorCount=2", "-cp", c.cp, main}
	cmd := exec.CommandContext(c.ctx, "java", append(jvm, args...)...)
	cmd.Dir = c.root
	cmd.Env = append(os.Environ(), "FLINK_CONF_DIR="+c.root)
	cmd.Stdout, cmd.Stderr = out, out
	requireDirectorySQL(t, cmd.Start())
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
		if t.Failed() {
			data, _ := os.ReadFile(out.Name())
			t.Logf("%s: %s", label, data[:min(4200, len(data))])
		}
	})
	return cmd
}

func (c flinkCluster) checkWorker(t *testing.T, name string, pid int) {
	t.Helper()
	end := time.Now().Add(65 * time.Second)
	for time.Now().Before(end) && c.ctx.Err() == nil {
		data, err := os.ReadFile(filepath.Join(c.root, name))
		if err == nil && strings.TrimSpace(string(data)) == strconv.Itoa(pid) {
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatalf("missing %s confirmation from TaskManager %d", name, pid)
}

func (c flinkCluster) waitReady(t *testing.T) {
	t.Helper()
	client := http.Client{Timeout: time.Second}
	for i := 0; i < 80 && c.ctx.Err() == nil; i++ {
		req, err := http.NewRequestWithContext(c.ctx, "GET", "http://127.0.0.1:"+c.rest+"/overview", nil)
		requireDirectorySQL(t, err)
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == 200 {
				return
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatal("Flink manager unavailable")
}

func (c *flinkCluster) configure(t *testing.T) {
	t.Helper()
	rpc, err := net.Listen("tcp4", "127.0.0.1:0")
	requireDirectorySQL(t, err)
	defer rpc.Close()
	rest, err := net.Listen("tcp4", "127.0.0.1:0")
	requireDirectorySQL(t, err)
	defer rest.Close()
	c.rest = strconv.Itoa(rest.Addr().(*net.TCPAddr).Port)
	config := fmt.Sprintf(`jobmanager.rpc.address: 127.0.0.1
jobmanager.rpc.port: %d
jobmanager.bind-host: 127.0.0.1
rest.address: 127.0.0.1
rest.bind-address: 127.0.0.1
rest.port: %s
taskmanager.bind-host: 127.0.0.1
taskmanager.host: 127.0.0.1
taskmanager.numberOfTaskSlots: 1
taskmanager.cpu.cores: 1.0
taskmanager.memory.framework.heap.size: 128m
taskmanager.memory.framework.off-heap.size: 128m
taskmanager.memory.jvm-metaspace.size: 256m
taskmanager.memory.jvm-overhead.min: 192m
taskmanager.memory.jvm-overhead.max: 192m
taskmanager.memory.task.heap.size: 256m
taskmanager.memory.task.off-heap.size: 0m
taskmanager.memory.managed.size: 96m
taskmanager.memory.network.min: 64m
taskmanager.memory.network.max: 64m
jobmanager.memory.process.size: 1024m
heartbeat.interval: 1000
heartbeat.timeout: 8000
parallelism.default: 1
io.tmp.dirs: %s
`, rpc.Addr().(*net.TCPAddr).Port, c.rest, filepath.ToSlash(c.root))
	requireDirectorySQL(t, os.WriteFile(filepath.Join(c.root, "flink-conf.yaml"), []byte(config), 0600))
}
