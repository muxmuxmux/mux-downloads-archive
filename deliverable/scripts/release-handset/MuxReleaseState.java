import android.database.Cursor;
import android.database.sqlite.SQLiteDatabase;

/**
 * Read-only handset release probe, run as the app with app_process.
 *
 * "queue" prints the Store version and the number of outbound sends that are still unsettled.
 * The release idle gate stops Mux only when that number is zero. A Blast route whose single
 * message ended as uncertain is settled: by contract it is never retried, so stopping the app
 * cannot resend or duplicate it.
 */
public final class MuxReleaseState {
    static final String UNSETTLED_SENDS = """
        SELECT
            (SELECT count(*) FROM most_blast_recipient
              WHERE status IN ('queued','waiting','sending'))
            + (SELECT count(*) FROM most_blast_recipient r
               WHERE r.status='accepted'
                 AND NOT (
                   SELECT count(*)=1 AND COALESCE(sum(it.send_status='uncertain'),0)=1
                   FROM most_item it
                   WHERE r.item_native_id<>'' AND it.native_id=r.item_native_id
                     AND it.conversation_id=r.conversation_id)
                 AND NOT (
                   SELECT count(*)=1 AND COALESCE(sum(it.send_status IN ('sent','delivered','read','failed')),0)=1
                   FROM most_item it
                   WHERE r.item_native_id<>'' AND it.native_id=r.item_native_id
                     AND it.conversation_id=r.conversation_id
                     AND NOT EXISTS (
                       SELECT 1 FROM most_blast_route br
                       WHERE br.recipient_id=r.id AND br.account_id<>it.account_id
                     )))
            + (SELECT count(*) FROM most_scheduled_send
               WHERE status='sending' OR (status='pending' AND COALESCE(error,'')=''
                 AND due_ts <= CAST(strftime('%s','now') AS INTEGER)*1000 + 180000))
        """;

    private static long count(SQLiteDatabase db, String sql) {
        try (Cursor row = db.rawQuery(sql, null)) {
            if (!row.moveToFirst()) throw new IllegalStateException("missing result");
            return row.getLong(0);
        }
    }

    public static void main(String[] args) throws Exception {
        int flags = SQLiteDatabase.OPEN_READONLY | SQLiteDatabase.NO_LOCALIZED_COLLATORS;
        try (var db = SQLiteDatabase.openDatabase("files/most/most.db", null, flags);
             var graph = SQLiteDatabase.openDatabase("files/most/graph.db", null, flags)) {
            if (args.length == 1 && args[0].equals("queue")) {
                System.out.println(count(db, "SELECT version FROM most_version") + " " + count(db, UNSETTLED_SENDS));
                return;
            }
            System.out.println("Store schema " + count(db, "SELECT version FROM most_version"));
            System.out.println("Graph schema " + count(graph, "SELECT CAST(value AS INTEGER) FROM g_meta WHERE key='version'"));
        }
    }
}
