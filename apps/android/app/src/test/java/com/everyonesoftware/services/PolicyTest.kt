package com.everyonesoftware.services

import org.junit.Assert.*
import org.junit.Test
class PolicyTest {
 @Test fun publisherAttentionIsSeparateFromHealthyContainersAndFilterSearch() {
  val publisher = Publisher("pub",Repository("org/repo"),"ghcr.io/org/repo","verified",reconciliation=Reconciliation("awaiting_publication"))
  assertTrue(publisher.attention)
  val snapshot = Snapshot(listOf(Project("site","running",listOf(Container("c","app","running")))),Monitor(true),emptyList(),Publishers(true,connections=listOf(publisher)))
  assertEquals(listOf(publisher),monitorPublisherAttention(snapshot,"Attention","repo"))
  assertTrue(monitorPublisherAttention(snapshot,"Updates","").isEmpty())
  assertTrue(monitorPublisherAttention(snapshot,"Attention","unrelated").isEmpty())
  assertFalse(projectNeedsAttention(snapshot.projects.single()))
 }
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
