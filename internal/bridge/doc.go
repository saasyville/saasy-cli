// Package bridge is how a Builder session reaches tickets, in two parts
// joined by the bridge folders.
//
// Inside the session's boundary runs the proxy, `saasy mcp-bridge`: the MCP
// server the vendor CLI starts, which forwards every tool call as a file
// into <run>/bridge/calls/ and reads the answer back from
// <run>/bridge/answers/. It holds no store and decides nothing.
//
// Outside, in the process that launched the session, runs the Broker: it
// polls calls/, checks the run token, the rules, and the caps, writes
// through the project's ticket service, and answers. The session can write
// calls/ and only read answers/, so it cannot forge an answer, and both
// folders stay after the run as its record of every bridge call.
package bridge
