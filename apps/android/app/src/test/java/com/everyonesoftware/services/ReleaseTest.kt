package com.everyonesoftware.services

import org.junit.Assert.*
import org.junit.Test

class ReleaseTest {
 private fun release() = ReleaseManifest(1,"android","0.1.12",12,"a".repeat(40),"com.everyonesoftware.services","services-android-0.1.12.apk","b".repeat(64),"c".repeat(64),"v0.1.12")
 @Test fun validatesExactPlatformIdentityAndPreventsDowngrade() {
  assertTrue(release().eligible(11)); assertFalse(release().eligible(12)); assertFalse(release().eligible(13))
  assertThrows(IllegalArgumentException::class.java) { release().copy(packageId="com.attacker").eligible(11) }
  assertThrows(IllegalArgumentException::class.java) { release().copy(file="../app.apk").eligible(11) }
  assertThrows(IllegalArgumentException::class.java) { release().copy(sourceCommit="short").eligible(11) }
 }
 @Test fun ambiguousSharedBuildAndChoreSubjectsRemainVisible() {
  val notes = groupChanges(listOf(CommitNote("a".repeat(40),"build: Update shared runtime"),CommitNote("b".repeat(40),"chore: Improve session handling"),CommitNote("c".repeat(40),"ci: Workflow"),CommitNote("d".repeat(40),"feat(windows): Title bar")))
  assertEquals(listOf("Update shared runtime","Improve session handling"),notes.improvements)
  assertEquals(4,notes.commits.size)
 }
 @Test fun breakingChangePrefixesPreserveSharedChangesButExcludeOtherPlatforms() {
  val notes = groupChanges(listOf(CommitNote("a".repeat(40),"build!: Update shared runtime"),CommitNote("b".repeat(40),"fix(android)!: Preserve sessions"),CommitNote("c".repeat(40),"feat(windows)!: Title bar"),CommitNote("d".repeat(40),"ci!: Workflow"),CommitNote("e".repeat(40),"docs!: README")))
  assertEquals(listOf("Update shared runtime"),notes.improvements)
  assertEquals(listOf("Preserve sessions"),notes.fixes)
  assertEquals(5,notes.commits.size)
 }
 @Test fun groupsRealSubjectsWithoutInventingClaims() {
  val notes = groupChanges(listOf(CommitNote("a".repeat(40),"[verified] feat(android): Native settings"), CommitNote("b".repeat(40),"fix: Session expiry"), CommitNote("c".repeat(40),"docs: README")))
  assertEquals(listOf("Native settings"), notes.improvements); assertEquals(listOf("Session expiry"), notes.fixes); assertEquals(3,notes.commits.size)
 }
}
