package com.everyonesoftware.services

import org.junit.Assert.*
import org.junit.Test
class PolicyTest {
 @Test fun staleServerObservationDisablesActionsEvenWhenHttpRefreshSucceeds() {
  val now = java.time.Instant.parse("2026-11-19T06:00:00Z").toEpochMilli()
  assertEquals("stale", monitorConnection(Monitor(true,"2026-11-19T05:58:00Z"),false,now))
  assertEquals("connected", monitorConnection(Monitor(true,"2026-11-19T05:59:59Z"),false,now))
  assertEquals("disconnected", monitorConnection(Monitor(false),false,now))
 }
 @Test fun activeServerOperationBlocksProjectUpdate() {
  val project = Project("site","running",listOf(Container("c","app","running",service="web",project="site",updateAvailable=true)),true)
  assertTrue(canReviewProject(project,emptyList()))
  assertFalse(canReviewProject(project,listOf(Operation("op","site","update","running",emptyList()))))
  assertFalse(canReviewProject(project.copy(name="Standalone"),emptyList()))
 }
 @Test fun runningUnverifiedIsNotHealthFailure() {
  assertFalse(projectNeedsAttention(Project("site","running",listOf(Container("c","app","running")))))
  assertTrue(projectNeedsAttention(Project("site","running",listOf(Container("c","app","running",health="unhealthy")))))
 }
}
