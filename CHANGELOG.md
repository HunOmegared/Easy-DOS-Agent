# Changelog

## 0.1 (not released yet)

* `EDA.COM`: TSR for DOS (8086 and up, about 4.5 KB resident). Own ARP / IPv4 /
  UDP on top of the packet driver; configuration from the mTCP file
  (`IPADDR`, `HOSTNAME`, `PACKETINT`) or from the command line; `/U` removes it.
  Operations: `HELLO`, `VIDEO`, `PEEK`, `KEYS`.
* `edahost`: command line (`list`, `info`, `screen`, `type`, `peek`) and MCP
  server over stdio (`dos_list_agents`, `dos_info`, `dos_screen`, `dos_type`,
  `dos_peek`). Finds agents by broadcast.
