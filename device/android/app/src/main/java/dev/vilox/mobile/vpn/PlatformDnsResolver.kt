package dev.vilox.mobile.vpn

import android.annotation.TargetApi
import android.net.DnsResolver
import android.net.Network
import android.os.CancellationSignal
import android.os.Looper
import java.io.IOException
import java.io.InterruptedIOException
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executor
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit

/** One capture's raw DNS transactions on its pinned underlying Network. */
@TargetApi(29)
internal class PlatformDnsResolver(private val network: Network) {
    private class Query {
        val cancellation = CancellationSignal()
        val completed = CountDownLatch(1)
        var answer: ByteArray? = null
        var error: IOException? = null
    }

    private val lock = java.lang.Object()
    private val pending = mutableSetOf<Query>()
    private val cancellationFinished = CountDownLatch(1)
    private val callbackTasks = Executors.newSingleThreadExecutor { task -> Thread(task, "vilox-vpn-dns") }
    private var closed = false
    private var callbacksClosed = false
    private var cancellationError: IOException? = null
    private val callbackExecutor = Executor { task ->
        synchronized(lock) {
            // Android can enqueue an already-cancelled FD notification after
            // cancelQuery returns. All queries have been cancelled and woken
            // before this gate closes; suppress that late delivery rather than
            // throwing RejectedExecutionException on Android's main Looper.
            if (!callbacksClosed) callbackTasks.execute(task)
        }
    }

    @Throws(IOException::class)
    fun resolve(originalQuery: ByteArray): ByteArray {
        check(Looper.myLooper() != Looper.getMainLooper()) { "VPN_DNS_REQUIRES_BACKGROUND_THREAD" }
        val query = Query()
        synchronized(lock) {
            if (closed) throw IOException("VPN_DNS_CANCELLED")
            pending.add(query)
        }
        try {
            try {
                DnsResolver.getInstance().rawQuery(network, originalQuery,
                    DnsResolver.FLAG_EMPTY,
                    callbackExecutor, query.cancellation, object : DnsResolver.Callback<ByteArray> {
                        override fun onAnswer(answer: ByteArray, rcode: Int) {
                            // Negative DNS RCODEs are real answers too. Preserve
                            // the complete wire response, including its ID.
                            complete(query, answer, null)
                        }

                        override fun onError(error: DnsResolver.DnsException) {
                            complete(query, null, IOException("VPN_DNS_RESOLUTION_FAILED(code=${error.code}): $error", error))
                        }
                    })
            } catch (error: Throwable) {
                val failure = IOException("VPN_DNS_DISPATCH_FAILED: $error", error)
                cancelQuery(query)?.let { failure.addSuppressed(it) }
                throw failure
            }
            try {
                query.completed.await()
            } catch (error: InterruptedException) {
                val failure = interrupted(error)
                cancelQuery(query)?.let { failure.addSuppressed(it) }
                throw failure
            }
            synchronized(lock) {
                query.error?.let { throw it }
                return query.answer ?: throw IOException("VPN_DNS_RESULT_UNCONFIRMED")
            }
        } finally {
            synchronized(lock) {
                pending.remove(query)
                lock.notifyAll()
            }
        }
    }

    /** Called by the tunnel's sole stop transition before its producer join. */
    @Throws(IOException::class)
    fun cancel() {
        val owned = synchronized(lock) {
            if (closed) null else {
                closed = true
                pending.toList().also { queries ->
                    // rawQuery may omit its callback when cancelled. Wake the
                    // synchronous JNI waiters with an error, never an answer.
                    queries.forEach { complete(it, null, IOException("VPN_DNS_CANCELLED")) }
                }
            }
        }
        if (owned != null) {
            try {
                owned.forEach { cancelQuery(it) }
            } finally { cancellationFinished.countDown() }
        }
        try { cancellationFinished.await() } catch (error: InterruptedException) { throw interrupted(error) }
        synchronized(lock) { cancellationError?.let { throw it } }
    }

    /** Joins all admitted query and callback work before claiming retirement. */
    @Throws(IOException::class)
    fun awaitRetirement() {
        check(Looper.myLooper() != Looper.getMainLooper()) { "VPN_DNS_RETIREMENT_REQUIRES_BACKGROUND_THREAD" }
        try { cancel() } catch (error: IOException) {
            // A failed cancellation remains a retirement error, but still join
            // the query waiters and all callback tasks already admitted.
            if (error is InterruptedIOException) throw error
        }
        try {
            synchronized(lock) {
                while (pending.isNotEmpty()) lock.wait()
                callbacksClosed = true
                callbackTasks.shutdown()
            }
            while (!callbackTasks.awaitTermination(Long.MAX_VALUE, TimeUnit.NANOSECONDS)) Unit
        } catch (error: InterruptedException) { throw interrupted(error) }
        synchronized(lock) { cancellationError?.let { throw it } }
    }

    private fun complete(query: Query, answer: ByteArray?, error: IOException?) = synchronized(lock) {
        if (query.completed.count == 0L) return@synchronized
        query.answer = answer
        query.error = error
        query.completed.countDown()
    }

    private fun cancelQuery(query: Query): IOException? {
        try { query.cancellation.cancel() } catch (error: Throwable) {
            val failure = IOException("VPN_DNS_CANCELLATION_FAILED: $error", error)
            synchronized(lock) {
                if (cancellationError == null) cancellationError = failure else cancellationError!!.addSuppressed(failure)
            }
            return failure
        }
        return null
    }

    private fun interrupted(cause: InterruptedException): InterruptedIOException {
        Thread.currentThread().interrupt()
        return InterruptedIOException("VPN_DNS_INTERRUPTED").also { it.initCause(cause) }
    }
}
