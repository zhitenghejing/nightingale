# Windows SNMP MIB 资料库

2026-12-02 归档用户提交的 24 个原始文件。按 IETF 标准资料、Microsoft 专有资料和厂商修订版保存。原文件保留原名、字节和文件内的版权声明。[逐文件索引](index.json) · [SHA-256 清单](SHA256SUMS)

## 核验结果

| 归档位置 | 数量 | 核验结论 |
| --- | ---: | --- |
| `originals/standards/` | 21 | 20 个模块忽略注释和空白后与对应 RFC 定义一致。另一个 `DS3-MIB` 的定义和 OID 与 RFC 3896 一致，有 6 处说明或联系信息字符串差异。 |
| `originals/microsoft/` | 2 | `MSFT-MIB` 的企业根 OID 和 IANA 登记一致。Microsoft 文档确认其 DHCP MIB 的用途，上传件可解析。两份文件的下载出处和与官方原件的字节一致性未核实。 |
| `originals/vendor-variants/` | 1 | `DISMAN-EVENT-MIB` 文件头注明含 Juniper 修改。与 RFC 2981 相比多出三个 StorageType 对象，按厂商修订版保存。 |

[IANA 企业编号](https://www.iana.org/assignments/enterprise-numbers/?q=311) · [Microsoft SNMP MIB 文档](https://learn.microsoft.com/en-us/windows/win32/snmp/the-snmp-management-information-base-mib-) · [RFC 3896](https://www.rfc-editor.org/rfc/rfc3896.html) · [RFC 2981](https://www.rfc-editor.org/rfc/rfc2981.html)

原始上传包缺少以下五个依赖。离线核验时，从 RFC Editor 和 IANA 补齐后，Net-SNMP 加载所有模块，标准对象和 Microsoft DHCP 示例 OID 均能解析。依赖来源也列在机器可读索引中。

| 依赖 | 原始包中的引用者 | 来源 |
| --- | --- | --- |
| `RFC-1212` | `RFC1213-MIB` | [RFC 1212](https://www.rfc-editor.org/rfc/rfc1212.html) |
| `PerfHist-TC-MIB` | `DS1-MIB`、`DS3-MIB` | [RFC 3593](https://www.rfc-editor.org/rfc/rfc3593.html) |
| `UUID-TC-MIB` | `ENTITY-MIB` | [RFC 6933](https://www.rfc-editor.org/rfc/rfc6933.html) |
| `IANA-ENTITY-MIB` | `ENTITY-MIB` | [IANA 模块](https://www.iana.org/assignments/ianaentity-mib/ianaentity-mib) |
| `IANAifType-MIB` | `IF-MIB` | [IANA 模块](https://www.iana.org/assignments/ianaiftype-mib/ianaiftype-mib) |

## 与当前 Windows SNMP 模板对照

| 查询对象 | 数字 OID | 当前模板中的用途 |
| --- | --- | --- |
| `SNMPv2-MIB::sysUpTime.0` | `1.3.6.1.2.1.1.3.0` | `snmp_uptime` |
| `HOST-RESOURCES-MIB::hrProcessorLoad` | `1.3.6.1.2.1.25.3.3.1.2` | `snmp_cpu_load` |
| `HOST-RESOURCES-MIB::hrStorageUsed` | `1.3.6.1.2.1.25.2.3.1.6` | `snmp_storage_used` |
| `IF-MIB::ifOperStatus` | `1.3.6.1.2.1.2.2.1.8` | 接口运行状态 |
| `IF-MIB::ifHCInOctets` | `1.3.6.1.2.1.31.1.1.1.6` | 64 位入流量参考定义。当前 Windows 基础模板采集 32 位计数器。 |

以上结论来自文件比对和离线解析。具体 Windows 主机开放的对象需要按型号、系统版本、角色和 SNMP 读取权限现场核对。DHCP MIB 适用于具备相应 SNMP 扩展的 DHCP 服务器。[当前 Windows SNMP 模板](../../../integrations/Windows_SNMP/markdown/README.md) · [Microsoft SNMP 系统文件](https://learn.microsoft.com/en-us/windows/win32/snmp/system-files-for-snmp)
