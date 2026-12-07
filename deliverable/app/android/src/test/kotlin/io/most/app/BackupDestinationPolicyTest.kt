package io.most.app

import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Assert.assertSame
import org.junit.Test

class BackupDestinationPolicyTest {
    private val folder = BackupDocumentId("synthetic", "opaque-root", "opaque-root")
    private val fresh = folder.copy(document = "fresh-id")
    private val older = folder.copy(document = "existing-id")
    private val name = "backup-random.age"

    @Test
    fun waitsOnlyForExplicitLoadingThenUsesTheCompleteListing() = runBlocking {
        val loading = IllegalStateException()
        val waits = mutableListOf<Long>()
        var queries = 0
        val listing = retryFolderLoading({ it === loading }, query = {
            if (++queries <= 2) throw loading
            setOf(fresh)
        }, wait = { waits.add(it) })
        assertEquals(setOf(fresh), listing)
        assertEquals(listOf(250L, 500L), waits)
    }

    @Test
    fun stopsAfterTheLoadingBudgetAndDoesNotRetryDenial() = runBlocking {
        val loading = IllegalStateException()
        val denied = SecurityException()
        for ((failure, attempts) in listOf(loading to 5, denied to 1)) {
            var queries = 0
            val result = runCatching {
                retryFolderLoading({ it === loading }, query = { queries++
                    throw failure }, wait = {})
            }
            assertSame(failure, result.exceptionOrNull())
            assertEquals(attempts, queries)
        }
    }

    @Test
    fun cancellationDuringLoadingDoesNotRequery() = runBlocking {
        val loading = IllegalStateException()
        var queries = 0
        val cancelled = CancellationException()
        val result = runCatching {
            retryFolderLoading({ it === loading }, query = { queries++
                throw loading }, wait = { throw cancelled })
        }
        assertSame(cancelled, result.exceptionOrNull())
        assertEquals(1, queries)
    }

    @Test
    fun rejectsTrackedOrPreviouslyListedIdEvenWhenProviderReturnsRequestedName() {
        assertFalse(isNewBackupDestination(older, folder, emptySet(), setOf(older), name, name))
        assertFalse(isNewBackupDestination(older, folder, setOf(older), emptySet(), name, name))
        assertTrue(isNewBackupDestination(fresh, folder, setOf(older), setOf(older), name, name))
    }

    @Test
    fun unknownMetadataAndOtherDocumentNamespacesCannotAuthorizeWrites() {
        for (candidate in listOf(folder, fresh.copy(authority = "other"), fresh.copy(tree = "other"))) {
            assertFalse(isNewBackupDestination(candidate, folder, emptySet(), emptySet(), name, name))
        }
        assertFalse(isNewBackupDestination(fresh, folder, emptySet(), emptySet(), name, null))
        assertFalse(isNewBackupDestination(fresh, folder, emptySet(), emptySet(), name, "older-backup.age"))
    }

    @Test
    fun removesOnlyAnOwnedUnwrittenDocumentThatReopensEmpty() {
        var deleted = 0
        var checkedMissing = 0
        fun remove(wrote: Boolean = false, owned: Boolean = true, firstByte: Int = -1, missing: Boolean = true) =
            removeUnwrittenBackup(wrote, { owned }, { firstByte }, { deleted++; true }, { checkedMissing++; missing })

        assertFalse(remove(wrote = true))
        assertFalse(remove(owned = false))
        assertFalse(remove(firstByte = 0))
        assertFalse(removeUnwrittenBackup(false, { true }, { throw SecurityException() }, { deleted++; true }, { true }))
        assertEquals(0, deleted)
        assertEquals(0, checkedMissing)

        assertFalse(remove(missing = false))
        assertTrue(remove())
        assertEquals(2, deleted)
        assertEquals(2, checkedMissing)
    }

    @Test
    fun incompleteListingOrAmbiguousAbsenceCannotForgetVerifiedCopies() {
        val copies = (1..3).map { VerifiedBackup("document-$it", "digest-$it", 100) }
        fun identity(copy: VerifiedBackup) = folder.copy(document = copy.document)
        val incomplete = reconcileMissingCopies(copies, null, ::identity) { error("Must not inspect partial results") }
        assertEquals(copies, incomplete)
        val remaining = reconcileMissingCopies(copies, setOf(identity(copies[0])), ::identity) {
            if (it == copies[1]) BackupDocumentPresence.ConfirmedMissing else BackupDocumentPresence.Unknown
        }
        assertEquals(listOf(copies[0], copies[2]), remaining)
    }

    @Test
    fun confirmedMissingCopiesFreeLedgerEntriesWithoutDeletingAnything() {
        val copies = (1..20).map { VerifiedBackup("document-$it", "digest-$it", 100) }
        fun identity(copy: VerifiedBackup) = folder.copy(document = copy.document)
        val remaining = reconcileMissingCopies(copies, setOf(identity(copies.last())), ::identity) {
            BackupDocumentPresence.ConfirmedMissing
        }
        assertEquals(listOf(copies.last()), remaining)
    }
    @Test
    fun explicitRecoveryPreservesCopiesThatStillVerifyOutsideTheListing() {
        val missing = VerifiedBackup("synthetic-missing", "digest-a", 100)
        val moved = VerifiedBackup("synthetic-moved", "digest-b", 100)
        val listed = VerifiedBackup("synthetic-listed", "digest-c", 100)
        val tracked = listOf(missing, moved, listed)
        fun identity(copy: VerifiedBackup) = folder.copy(document = copy.document)
        val listing = setOf(identity(listed))

        assertEquals(emptySet<VerifiedBackup>(), forgettableBackupCopies(tracked, null, ::identity) {
            error("Incomplete listings must not trigger recovery")
        })
        val preview = forgettableBackupCopies(tracked, listing, ::identity) { it == moved }
        assertEquals(setOf(missing), preview)

        val rechecked = forgettableBackupCopies(tracked, listing, ::identity) { it == missing }
        assertEquals(emptySet<VerifiedBackup>(), rechecked.intersect(preview))
    }

}
