package collection

import (
	"fmt"

	"github.com/ccfos/nightingale/v6/models"
)

func LinuxSSHPanelQueries(device models.MonitorDevice, panel string) (map[string]string, error) {
	if device.Protocol != "ssh" {
		return nil, bad("Linux SSH panels require an SSH device")
	}

	var queries map[string]string
	switch panel {
	case "asset":
		queries = map[string]string{
			"CPU 核数": "linux_ssh_cpu_count",
			"物理内存总量": "linux_ssh_memory_total_bytes",
			"设备运行时间": "linux_ssh_uptime_seconds",
			"系统版本":   "linux_ssh_os_info",
		}
	case "cpu":
		queries = map[string]string{
			"CPU 使用率":   `100 * linux_ssh_cpu_usage_ratio{cpu="all"}`,
			"1 分钟平均负载":  "linux_ssh_load1",
			"5 分钟平均负载":  "linux_ssh_load5",
			"15 分钟平均负载": "linux_ssh_load15",
		}
	case "memory":
		queries = map[string]string{
			"有效内存使用率（扣除 buffers/cache）": "100 * (1 - linux_ssh_memory_available_bytes / (linux_ssh_memory_total_bytes > 0))",
			"物理内存占用率（含 buffers/cache）":  "100 * (1 - linux_ssh_memory_free_bytes / (linux_ssh_memory_total_bytes > 0))",
			"Swap 使用率":   "100 * (1 - linux_ssh_swap_free_bytes / (linux_ssh_swap_total_bytes > 0))",
			"Swap 总量":    "linux_ssh_swap_total_bytes",
			"物理内存总量":     "linux_ssh_memory_total_bytes",
			"物理内存空闲量":    "linux_ssh_memory_free_bytes",
			"有效内存已用量":    "linux_ssh_memory_total_bytes - linux_ssh_memory_available_bytes",
			"内存 buffers": "linux_ssh_memory_buffers_bytes",
			"内存 cache":   "linux_ssh_memory_cached_bytes",
		}
	case "network":
		queries = map[string]string{
			"网络接收速率": "8 * rate(linux_ssh_network_receive_bytes_total[5m])",
			"网络发送速率": "8 * rate(linux_ssh_network_transmit_bytes_total[5m])",
			"网络延迟":   "ping_average_response_ms",
			"丢包率":    "ping_percent_packet_loss",
		}
	case "disk":
		queries = map[string]string{
			"磁盘使用率": "100 * linux_ssh_filesystem_used_bytes / (linux_ssh_filesystem_size_bytes > 0)",
			"磁盘总量":  "linux_ssh_filesystem_size_bytes",
			"磁盘空闲量": "linux_ssh_filesystem_available_bytes",
			"磁盘已用量": "linux_ssh_filesystem_used_bytes",
		}
	case "io":
		queries = map[string]string{
			"磁盘读取 IOPS": "rate(linux_ssh_disk_reads_total[5m])",
			"磁盘写入 IOPS": "rate(linux_ssh_disk_writes_total[5m])",
			"磁盘读取速率":    "rate(linux_ssh_disk_read_bytes_total[5m])",
			"磁盘写入速率":    "rate(linux_ssh_disk_written_bytes_total[5m])",
		}
	case "process":
		queries = map[string]string{
			"进程 CPU 使用率": "linux_ssh_process_group_cpu_percent",
			"进程内存使用量":    "linux_ssh_process_group_rss_bytes",
			"物理内存总量":     "linux_ssh_memory_total_bytes",
		}
	case "ports":
		fresh := max(90, device.IntervalSeconds*3)
		sockets := fmt.Sprintf("(linux_ssh_listening_socket and (time() - timestamp(linux_ssh_listening_socket) < %d))", fresh)
		tcp := fmt.Sprintf("(linux_ssh_tcp_listeners_by_port and (time() - timestamp(linux_ssh_tcp_listeners_by_port) < %d))", fresh)
		queries = map[string]string{
			"监听端口": sockets + ` or on(protocol, port) label_replace(` + tcp + `, "protocol", "tcp", "port", ".+")`,
		}
	default:
		return nil, bad("invalid Linux SSH dashboard panel")
	}
	for name, query := range queries {
		scoped, err := scopeExpression(query, device)
		if err != nil {
			return nil, err
		}
		queries[name] = scoped
	}
	return queries, nil
}
