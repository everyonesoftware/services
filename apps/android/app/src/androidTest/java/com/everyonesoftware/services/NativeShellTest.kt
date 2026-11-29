package com.everyonesoftware.services

import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import org.junit.Rule
import org.junit.Test

class NativeShellTest {
 @get:Rule val compose = createAndroidComposeRule<MainActivity>()
 @Test fun disconnectedNativeShellStartsMonitorAndSettingsVersionFirst() {
  compose.onNode(hasText("Monitor") and hasClickAction()).assertIsSelected()
  compose.onNodeWithText("Connect to your server").assertExists()
  compose.onNodeWithText("Settings").performClick()
  compose.onNodeWithText("Current Version: ${BuildConfig.VERSION_NAME}").assertExists()
  compose.onNodeWithText("Not checked").assertExists()
  compose.onNodeWithText("Connection").assertExists()
  compose.onNodeWithText("Password").assertExists()
 }
}
