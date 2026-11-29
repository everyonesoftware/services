package com.everyonesoftware.services

import kotlinx.coroutines.runBlocking
import org.junit.Assert.*
import org.junit.Test
import okhttp3.mockwebserver.*

class LogsTest {
 @Test fun olderPageRetainsVisibleLineAndPartialWarningsWhileFollowDrainsInOrder() {
  val a = LogEntry("z","t","c","web","stdout","older")
  val b = a.copy(id="a",message="visible")
  val warning = LogWarning("missing","worker","Unavailable")
  val first = LogWindow().accept(LogPage(listOf(b),true,"opaque-old","opaque-new",warnings=listOf(warning)))
  val older = first.accept(LogPage(listOf(a),false,nextAfter="unused"),older=true)
  assertEquals(1,older.anchorIndex("a")); assertEquals(listOf(warning),older.warnings)
  assertEquals("opaque-new",older.after)
  val next = older.accept(LogPage(listOf(b.copy(id="q")),false,nextAfter="next-page",hasNewer=true),newer=true)
  assertTrue(next.hasNewer); assertEquals(listOf("z","a","q"),next.entries.map { it.id })
  assertEquals(listOf(warning),next.warnings)
  assertThrows(IllegalStateException::class.java) { next.accept(LogPage(emptyList(),false,nextAfter="next-page",hasNewer=true),newer=true) }
 }
 @Test fun preservesOpaqueServerOrderAndDeduplicatesWithBound() {
  val a = LogEntry("z", "a", "c", "app", "stdout", "old")
  val b = a.copy(id = "a", message = "new")
  assertEquals(listOf(a,b), mergeLogs(listOf(a), listOf(a,b), false, 2))
  assertEquals(listOf(b), mergeLogs(listOf(a), listOf(b), false, 1))
 }
 @Test fun scopeRejectsCombinedCursorsBeforeRequest() = runBlocking {
  MockWebServer().use { server ->
   val api = ServerApi(server.url("/").toString())
   try { api.logs("p", null, "older", "newer"); fail("accepted both cursors") } catch (_: IllegalArgumentException) { }
   assertEquals(0, server.requestCount)
  }
 }
 @Test fun publisherReconciliationIsNotHealthy() {
  val p = Publisher("x", Repository("org/repo"), "ghcr.io/org/repo", "verified", reconciliation = Reconciliation("review_required"))
  assertTrue(p.attention)
 }
}
