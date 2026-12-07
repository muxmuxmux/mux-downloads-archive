package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class PhoneSmsTest {
    @Test
    fun doesNotSelectPhoneSmsAsAnInAppSendTarget() {
        val sms = PersonChannel(id = 1, network = PhoneSmsNetwork, kind = "dm")
        val bridge = PersonChannel(id = 2, network = "gmessages", kind = "dm")
        val person = PersonDetail(id = 3, channels = listOf(sms, bridge), replyConversationId = sms.id)
        assertFalse(sms.canSend())
        assertEquals(ReplyTarget.Existing(bridge), resolveReply(person, ReplyTarget.Existing(sms)))
        assertNull(resolveReply(person.copy(channels = listOf(sms)), null))
        assertNull(filterTarget(person, emptyList(), PhoneSmsNetwork))
    }

    @Test
    fun filteredPhoneHistoryAndExternalAddressCannotOverrideAnInAppAccount() {
        val calls = PersonChannel(1, network = PhoneNetwork)
        val calendar = PersonChannel(2, network = "androidcalendar", kind = "event")
        val messages = PersonChannel(3, accountId = "gmessages:fixture", network = "gmessages", kind = "dm")
        val external = NewChatOption(PhoneSmsNetwork, openUrl = "smsto:+16135550102", available = true)
        val person = PersonDetail(1, channels = listOf(calls, calendar, messages), newChats = listOf(external))
        assertNull(filterTarget(person, emptyList(), PhoneNetwork))
        assertNull(filterTarget(person, emptyList(), "androidcalendar"))
        assertNull(resolveReply(person.copy(channels = emptyList()), ReplyTarget.New(external)))
        assertTrue(person.forPersonComposer(emptyList()).channels.isEmpty())
        val paired = Account("gmessages:fixture", network = "gmessages")
        assertEquals(listOf(messages), person.forPersonComposer(listOf(paired)).channels)
    }

    @Test
    fun offersExplicitExternalSmsCompose() {
        val link = "smsto:+16135550102"
        assertEquals(listOf(OpenInAppEntry("Open SMS app", PhoneSmsNetwork, link)),
            openInAppEntries(listOf(OpenInAppSource(PhoneSmsNetwork, url = link))))
    }
}
