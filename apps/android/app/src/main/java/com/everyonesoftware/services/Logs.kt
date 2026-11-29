package com.everyonesoftware.services

import kotlinx.serialization.Serializable
@Serializable data class LogEntry(val id: String, val timestamp: String, val containerId: String, val container: String, val stream: String, val message: String) {
 val size get() = id.length + timestamp.length + containerId.length + container.length + message.length
}
@Serializable data class LogWarning(val containerId: String = "", val container: String = "", val message: String)
@Serializable data class LogPage(val entries: List<LogEntry>, val hasMore: Boolean, val nextCursor: String? = null, val nextAfter: String? = null, val hasNewer: Boolean = false, val warnings: List<LogWarning> = emptyList())
data class LogWindow(
 val entries: List<LogEntry> = emptyList(), val cursor: String? = null, val after: String? = null,
 val more: Boolean = false, val hasNewer: Boolean = false, val warnings: List<LogWarning> = emptyList(), val trimmed: Boolean = false
) {
 fun anchorIndex(id: String?) = entries.indexOfFirst { it.id == id }.coerceAtLeast(0)
 fun accept(page: LogPage, older: Boolean = false, newer: Boolean = false): LogWindow {
  require(!older || !newer)
  check(!page.hasMore || page.nextCursor != null) { "Older history unavailable: missing cursor. Reset log history." }
  check(!page.hasNewer || (page.nextAfter != null && (!newer || page.nextAfter != after))) { "Live log cursor did not advance. Reset log history." }
  val previous = if(older || newer) entries else emptyList()
  val merged = mergeLogs(previous,page.entries,older)
  return LogWindow(merged,if(newer) cursor else page.nextCursor,if(older) after else page.nextAfter,
   if(newer) more else page.hasMore,page.hasNewer,
   ((if(older || newer) warnings else emptyList()) + page.warnings).distinct(),
   trimmed || merged.size < (previous+page.entries).distinctBy { it.id }.size)
 }
}

fun mergeLogs(current: List<LogEntry>, incoming: List<LogEntry>, older: Boolean, limit: Int = 10_000): List<LogEntry> {
 val combined = (if (older) incoming + current else current + incoming).distinctBy { it.id }
 val result = mutableListOf<LogEntry>(); var size = 0
 for (entry in if (older) combined else combined.asReversed()) {
  size += entry.size
  if (result.size >= limit || size > 8 * 1024 * 1024) break
  result += entry
 }
 return if (older) result else result.asReversed()
}
suspend fun ServerApi.logs(project: String, container: String?, cursor: String? = null, after: String? = null): LogPage {
 require(cursor == null || after == null)
 val url = origin.newBuilder().addPathSegments("api/logs").addQueryParameter("project", project).addQueryParameter("limit", "200").apply {
  container?.let { addQueryParameter("container", it) }; cursor?.let { addQueryParameter("cursor", it) }; after?.let { addQueryParameter("after", it) }
 }.build()
 return wire.decodeFromString<LogPage>(request(url.encodedPath + "?" + url.encodedQuery)).also { page ->
  check(page.entries.sumOf { it.size.toLong() } <= 8 * 1024 * 1024 && page.entries.all { it.stream in setOf("stdout", "stderr", "tty") }) { "Invalid or oversized log page" }
 }
}
