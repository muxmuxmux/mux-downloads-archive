package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals

class MeChatTest {
    @Test
    fun messageFromProfileOpensOneUnfilteredChatWithTheOriginalSendTarget() {
        val me = 7L
        val stack = BackStack(Screen.Hub, Screen.Person(me, listOf("telegram")), Screen.Profile(me))
        stack.openChatFromProfile(me)
        assertEquals(listOf(Screen.Hub, Screen.Person(me)), stack.screens)
        val whatsapp = PersonChannel(id = 42, network = "whatsapp", accountId = "whatsapp:fixture", kind = "dm")
        val telegram = PersonChannel(id = 84, network = "telegram", accountId = "telegram:fixture", kind = "dm")
        val person = PersonDetail(id = me, isSelf = true, channels = listOf(telegram, whatsapp), replyConversationId = whatsapp.id)
        assertEquals(ReplyTarget.Existing(whatsapp), resolveReply(person, null))
        assertEquals(ReplyTarget.Existing(telegram), resolveReply(person, ReplyTarget.Existing(telegram)))
        stack.pop()
        assertEquals(listOf(Screen.Hub), stack.screens)
    }
}
