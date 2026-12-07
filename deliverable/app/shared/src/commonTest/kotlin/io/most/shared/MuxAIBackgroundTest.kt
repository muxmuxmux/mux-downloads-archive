package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The mux profile's Background AI setting (mux-ai.md "Background AI setting"). Synthetic data only. */
class MuxAIBackgroundTest {
    // Values a Core might serve; deliberately not the shipped defaults, so the copy must come from them.
    private val served = MuxAIBackground(
        mode = "limited",
        limits = MuxAIBackgroundLimits(runCalls = 4, runTokens = 30000, runMinutes = 3, dailyRuns = 25, accountDailyTokens = 250000),
        defaults = MuxAIBackgroundLimits(runCalls = 3, runTokens = 20000, runMinutes = 2, dailyRuns = 20, accountDailyTokens = 200000),
        maximums = MuxAIBackgroundLimits(runCalls = 20, runTokens = 1000000, runMinutes = 10, dailyRuns = 1000, accountDailyTokens = 10000000),
        run = MuxAIRunBounds(calls = 4, tokens = 30000, minutes = 3),
        usage = MuxAIBackgroundUsage(day = "2026-12-02",
            accounts = listOf(MuxAIBackgroundUsageRow(id = "muxai:01", tokens = 12)),
            rules = listOf(MuxAIBackgroundUsageRow(id = "rule_a", runs = 5)),
            followups = listOf(MuxAIBackgroundUsageRow(id = "fu_a", runs = 7))),
    )
    private val accounts = listOf("muxai:01" to "Example", "muxai:02" to "ChatGPT")

    @Test
    fun threeWayStateFollowsCoresWireNames() {
        assertEquals(listOf("Off", "With limits", "No limits"), MuxAIBackgroundMode.entries.map { it.title })
        assertEquals(MuxAIBackgroundMode.Off, MuxAIBackgroundMode.of("off"))
        assertEquals(MuxAIBackgroundMode.Limited, MuxAIBackgroundMode.of("limited"))
        assertEquals(MuxAIBackgroundMode.Unlimited, MuxAIBackgroundMode.of("unlimited"))
        // Anything unknown is Core's default.
        assertEquals(MuxAIBackgroundMode.Limited, MuxAIBackgroundMode.of("sometimes"))
        assertEquals(MuxAIBackgroundMode.Unlimited, served.copy(mode = "unlimited").choice)
    }

    @Test
    fun decodesCoresFieldNames() {
        val bg = MostJson.decodeFromString(MuxAIBackground.serializer(), """{"mode":"off",
            "limits":{"run_calls":3,"run_tokens":20000,"run_minutes":2,"daily_runs":20,"account_daily_tokens":200000},
            "defaults":{"run_calls":3,"run_tokens":20000,"run_minutes":2,"daily_runs":20,"account_daily_tokens":200000},
            "maximums":{"run_calls":20,"run_tokens":1000000,"run_minutes":10,"daily_runs":1000,"account_daily_tokens":10000000},
            "run":{"calls":3,"tokens":20000,"minutes":2},
            "usage":{"day":"2026-12-02","accounts":[{"id":"muxai:01","runs":0,"tokens":12}],"rules":[],"followups":[]}}""")
        assertEquals(MuxAIBackgroundMode.Off, bg.choice)
        assertEquals(200000, bg.limits.accountDailyTokens)
        assertEquals(10, bg.maximums.runMinutes)
        assertEquals(12L, bg.usage.accounts.single().tokens)
        // The set request carries Core's names.
        val sent = MostJson.encodeToJsonElement(MuxAIBackgroundLimits.serializer(), bg.limits).toString()
        assertTrue("\"account_daily_tokens\":200000" in sent && "\"run_calls\":3" in sent, sent)
    }

    @Test
    fun limitFieldsTakeWholeNumbersInTheServedRange() {
        assertEquals(20, muxAILimitValue("20", 20))
        assertEquals(1, muxAILimitValue(" 1 ", 20))
        assertEquals(200000, muxAILimitValue("200,000", 10000000))
        for (bad in listOf("", "0", "-1", "21", "1.5", "3e2", "abc", "99999999999")) {
            assertNull(muxAILimitValue(bad, 20), bad)
        }
        assertNull(muxAILimitError("7", 20))
        assertEquals("Enter a whole number from 1 to 10,000,000", muxAILimitError("10000001", 10000000))
        // Only valid edits make new limits; the rest keep their values.
        val edited = muxAIEditedLimits(served.limits, mapOf(MuxAIBackgroundLimit.DailyRuns to "50"), served.maximums)
        assertEquals(served.limits.copy(dailyRuns = 50), edited)
        assertNull(muxAIEditedLimits(served.limits, mapOf(MuxAIBackgroundLimit.RunCalls to "21"), served.maximums))
    }

    @Test
    fun usageIsShownNextToItsLimit() {
        assertEquals("12 of 200,000 tokens today", muxAIUsageOf(12, 200000, "token", "tokens"))
        assertEquals("1 token today", muxAIUsageOf(1, null, "token", "tokens"))
        assertEquals(listOf("Example: 12 of 250,000 tokens today", "ChatGPT: 0 of 250,000 tokens today"),
            muxAIBackgroundUsageLines(MuxAIBackgroundLimit.AccountDailyTokens, served, accounts, capped = true))
        assertEquals(listOf("Busiest rule or follow-up: 7 of 25 runs today"),
            muxAIBackgroundUsageLines(MuxAIBackgroundLimit.DailyRuns, served, accounts, capped = true))
        // No limits shows usage without a cap; per-run limits have no daily usage.
        assertEquals(listOf("Busiest rule or follow-up: 7 runs today"),
            muxAIBackgroundUsageLines(MuxAIBackgroundLimit.DailyRuns, served, accounts, capped = false))
        assertEquals(emptyList(), muxAIBackgroundUsageLines(MuxAIBackgroundLimit.RunCalls, served, accounts, capped = true))
        // An account that was removed still shows what it used today.
        assertEquals(listOf("Removed account: 12 of 250,000 tokens today"),
            muxAIBackgroundUsageLines(MuxAIBackgroundLimit.AccountDailyTokens, served, emptyList(), capped = true))
    }

    @Test
    fun copyShowsTheServedValues() {
        assertEquals("Model calls per run (1 to 20, default 3)", muxAILimitLabel(MuxAIBackgroundLimit.RunCalls, served))
        assertEquals("Tokens a day for each account (1 to 10,000,000, default 200,000)",
            muxAILimitLabel(MuxAIBackgroundLimit.AccountDailyTokens, served))
        val other = served.copy(maximums = served.maximums.copy(runCalls = 12), defaults = served.defaults.copy(runCalls = 2))
        assertEquals("Model calls per run (1 to 12, default 2)", muxAILimitLabel(MuxAIBackgroundLimit.RunCalls, other))
        val unlimited = served.copy(mode = "unlimited", run = MuxAIRunBounds(calls = 17, tokens = 0, minutes = 9))
        assertEquals(listOf(
            "No daily caps or token budgets. Each run still stops after 17 model calls or 9 minutes, like a chat reply, " +
                "and your provider's own rate limits still apply.",
            "Sending limits that protect your accounts still apply.",
        ), muxAIBackgroundNotes(unlimited))
        for (mode in listOf("off", "limited", "unlimited")) {
            val notes = muxAIBackgroundNotes(served.copy(mode = mode))
            assertEquals("Sending limits that protect your accounts still apply.", notes.last(), mode)
        }
        assertTrue(muxAIBackgroundNotes(served.copy(mode = "off")).first().startsWith("Background AI is off. Rules don't start AI runs"))
    }
}
