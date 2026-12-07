package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertIs
import kotlin.test.assertTrue

// Setup's automation against a fake Takeout-like page (google-photos.md "Setup"): the page is a
// list of accessible controls whose state changes as they are clicked, the way the browser's
// snapshot script reports it.
class TakeoutSetupAutomationTest {
    /** A fake export page: two screens, product selection then the export's settings. */
    private class FakeTakeout(val monthly: Boolean = true, val incremental: Boolean = true) {
        var screen = 1
        val products = mutableMapOf("Google Photos" to true, "Mail" to true, "Drive" to true)
        var frequency = "Export once"
        var after = "Everything in my library"
        var type = ".tgz"
        var size = "2 GB"
        var open = ""
        var created = false

        fun snapshot(): PageSnapshot {
            val c = mutableListOf<PageControl>()
            fun add(role: String, label: String, checked: Boolean? = null) = c.add(PageControl(c.size, role, label, checked))
            var text = ""
            if (created) return PageSnapshot(text = "Export progress\nGoogle is creating a copy of files from Google Photos")
            if (screen == 1) {
                add("button", "Deselect all")
                for ((name, on) in products) add("checkbox", "Select $name", on)
                if (products["Google Photos"] == true) text += "All photo albums included\n"
                add("button", "Next step")
            } else {
                add("option", "Send download link via email", true)
                add("radio", "Export once", frequency == "Export once")
                if (monthly) add("radio", "Export every month for 1 year", frequency == "monthly")
                add("radio", "Export every 2 months for 1 year", frequency == "2 months")
                if (incremental) {
                    add("radio", "Everything in my library", after == "Everything in my library")
                    add("radio", "Only new and updated items", after == "Only new and updated items")
                }
                add("combobox", "File type $type")
                if (open == "type") for (t in listOf(".zip", ".tgz")) add("option", t, t == type)
                add("combobox", "File size $size")
                if (open == "size") for (s in listOf("1 GB", "2 GB", "4 GB", "10 GB", "50 GB")) add("option", s, s == size)
                add("button", "Create export")
            }
            return PageSnapshot(c, text)
        }

        fun click(i: Int) {
            val ctl = snapshot().controls[i]
            when {
                ctl.label == "Deselect all" -> products.keys.forEach { products[it] = false }
                ctl.label.startsWith("Select ") -> products[ctl.label.removePrefix("Select ")] = !(products[ctl.label.removePrefix("Select ")] ?: false)
                ctl.label == "Next step" -> screen = 2
                ctl.label == "Export every month for 1 year" -> frequency = "monthly"
                ctl.label == "Export every 2 months for 1 year" -> frequency = "2 months"
                ctl.label == "Only new and updated items" -> after = ctl.label
                ctl.label.startsWith("File type") -> open = "type"
                ctl.label.startsWith("File size") -> open = "size"
                ctl.role == "option" && open == "type" -> { type = ctl.label; open = "" }
                ctl.role == "option" && open == "size" -> { size = ctl.label; open = "" }
                ctl.label == "Create export" -> created = true
            }
        }
    }

    /** Runs the automation as the browser does; returns the tasks done with their notes, or where it stopped. */
    private fun run(page: FakeTakeout): Pair<Map<SetupTask, String>, SetupMove.Stuck?> {
        val done = linkedMapOf<SetupTask, String>()
        for (task in SetupTask.entries) {
            var tries = 0
            while (true) {
                when (val m = planSetup(task, page.snapshot(), tries)) {
                    is SetupMove.Click -> { page.click(m.control); tries++ }
                    is SetupMove.Done -> { done[task] = m.note; break }
                    is SetupMove.Stuck -> return done to m
                }
                check(tries < 10)
            }
        }
        return done to null
    }

    @Test
    fun fillsInEveryStepAndCreates() {
        val page = FakeTakeout()
        val (done, stuck) = run(page)
        assertEquals(null, stuck)
        assertEquals(SetupTask.entries.toList(), done.keys.toList())
        assertEquals(mapOf("Google Photos" to true, "Mail" to false, "Drive" to false), page.products)
        assertEquals("monthly", page.frequency)
        assertEquals("Only new and updated items", page.after)
        assertEquals(".zip", page.type)
        assertEquals("50 GB", page.size)
        assertTrue(page.created)
    }

    @Test
    fun everyTwoMonthsWhenMonthlyIsMissing() {
        val page = FakeTakeout(monthly = false)
        val (done, stuck) = run(page)
        assertEquals(null, stuck)
        assertEquals("2 months", page.frequency)
        assertTrue(done.getValue(SetupTask.Frequency).contains("every 2 months"))
    }

    @Test
    fun stopsWhenAStepIsMissing() {
        // No "Only new and updated items": most stops before it and never creates the export.
        val page = FakeTakeout(incremental = false)
        val (done, stuck) = run(page)
        assertIs<SetupMove.Stuck>(stuck)
        assertEquals(SetupTask.Incremental, stuck.task)
        assertTrue(SetupTask.Create !in done)
        assertTrue(!page.created)
        assertEquals(listOf("After the first export: choose Only new and updated items.", "File type: .zip. Size: 50 GB.", "Tap Create export."),
            setupStepsLeft(stuck.task))
    }

    @Test
    fun aClickThatDoesNotTakeStops() {
        // A page whose Deselect all does nothing: two tries, then stop.
        val snap = FakeTakeout().snapshot()
        assertIs<SetupMove.Click>(planSetup(SetupTask.DeselectAll, snap, 0))
        assertIs<SetupMove.Stuck>(planSetup(SetupTask.DeselectAll, snap, 2))
        // An empty page (not Takeout's) is never clicked.
        assertIs<SetupMove.Stuck>(planSetup(SetupTask.DeselectAll, PageSnapshot(), 0))
    }

    @Test
    fun createChecksTheFinalSelectionAndNeverSubmitsTwice() {
        val page = FakeTakeout().apply {
            screen = 2
            frequency = "monthly"
            after = "Only new and updated items"
            type = ".zip"
            size = "50 GB"
        }
        assertIs<SetupMove.Click>(planSetup(SetupTask.Create, page.snapshot()))
        assertIs<SetupMove.Stuck>(planSetup(SetupTask.Create, page.snapshot(), tries = 1))
        page.size = "2 GB"
        assertIs<SetupMove.Stuck>(planSetup(SetupTask.Create, page.snapshot()))
    }

    @Test
    fun panelSteps() {
        val titles = listOf("Sign in to Google", "Confirm the account", "Choosing Google Photos", "Settings", "Creating export", "Done")
        val start = setupPanel(SetupPanelInput())
        assertEquals(titles, start.map { it.title })
        assertEquals(StepState.Active, start[0].state)

        val confirm = setupPanel(SetupPanelInput(phase = SetupPhase.Confirm, account = "alice@example.com"))
        assertEquals(StepState.Active, confirm[1].state)
        assertEquals("alice@example.com\n$TakeoutSignInNote", confirm[1].detail)

        val busy = setupPanel(SetupPanelInput(phase = SetupPhase.Automating, account = "alice@example.com",
            done = mapOf(SetupTask.DeselectAll to "", SetupTask.SelectPhotos to "", SetupTask.NextStep to ""), current = SetupTask.Frequency))
        assertEquals(listOf(StepState.Done, StepState.Done, StepState.Done, StepState.Active, StepState.Todo, StepState.Todo), busy.map { it.state })

        val stuck = setupPanel(SetupPanelInput(phase = SetupPhase.Stuck, current = SetupTask.Incremental, stuckReason = "“Only new and updated items” wasn't found",
            done = mapOf(SetupTask.DeselectAll to "", SetupTask.SelectPhotos to "", SetupTask.NextStep to "")))
        assertEquals(StepState.Attention, stuck[3].state)

        val created = setupPanel(SetupPanelInput(phase = SetupPhase.Created, done = SetupTask.entries.associateWith { "" }))
        assertTrue(created.all { it.state == StepState.Done })
        assertEquals(SetupDoneText, created[5].detail)
    }
}
