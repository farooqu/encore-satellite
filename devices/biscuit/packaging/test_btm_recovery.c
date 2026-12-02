/* Host doubles for the BTM worker. No device, firmware, or I/O is involved. */
#include <assert.h>
#include <stdarg.h>
#include <stdio.h>
#include <string.h>

typedef int INT32;
typedef unsigned int UINT32;
typedef unsigned char UINT8;
typedef void VOID;
#define STP_ASSERT_INFO_SIZE 64
static struct {
	int lock;
	struct { UINT32 assert_from_host, drv_type, reason; } host_assert_info;
} debug_state = { .host_assert_info = { 1, 4, 37 } }, *g_stp_dbg_cpupcr = &debug_state;
typedef struct { int opId; } STP_BTM_OP;
typedef struct { int dump_state, wq_spinlock, rFreeOpQ; } MTKSTP_BTM_T;
enum { STP_DUMP_IDLE, STP_DUMP_PENDING, STP_DUMP_RUNNING };
enum { STP_OPID_BTM_PAGED_DUMP, STP_OPID_BTM_PAGED_TRACE, STP_OPID_BTM_RST };

static int calls[3], enabled, cleanup;
static char log_text[512];

static int atomic_cmpxchg(int *value, int expected, int next)
{
	int old = *value;
	if (old == expected)
		*value = next;
	return old;
}

#define atomic_set_release(value, next) (*(value) = (next))
#define osal_lock_unsleepable_lock(lock) ((void)(lock))
#define osal_unlock_unsleepable_lock(lock) ((void)(lock))
#define osal_lock_sleepable_lock(lock) ((void)(lock))
#define osal_unlock_sleepable_lock(lock) ((void)(lock))
#define RB_COUNT(queue) (*(queue))
#define STP_BTM_WARN_FUNC(...) pr_info(__VA_ARGS__)

static void pr_info(const char *format, ...)
{
	va_list args;
	size_t offset = strlen(log_text);
	va_start(args, format);
	vsnprintf(log_text + offset, sizeof(log_text) - offset, format, args);
	va_end(args);
}

static int _stp_btm_handler(MTKSTP_BTM_T *btm, STP_BTM_OP *op)
{
	assert(btm->dump_state == STP_DUMP_RUNNING);
	/* Attribution must survive even when collection does not complete. */
	assert(strstr(log_text, "host_assert_state "));
	++calls[op->opId];
	return op->opId == STP_OPID_BTM_PAGED_DUMP ? -22 :
	       op->opId == STP_OPID_BTM_PAGED_TRACE ? -2 : 0;
}

static int mtk_wcn_stp_ctx_restore(void) { return enabled; }
static void stp_btm_reset_btm_wq(MTKSTP_BTM_T *btm) { assert(btm != NULL); ++cleanup; }
static void mtk_wcn_stp_coredump_start_ctrl(int state) { assert(state == 0); }

#include "btm_recovery_under_test.h"

int main(void)
{
	MTKSTP_BTM_T btm = { .dump_state = STP_DUMP_PENDING, .rFreeOpQ = 2 };
	enabled = 1;
	assert(stp_btm_run_dump_recovery(&btm) == 1);
	assert(calls[0] == 1 && calls[1] == 1 && calls[2] == 1 && cleanup == 1);
	assert(btm.dump_state == STP_DUMP_IDLE && stp_btm_run_dump_recovery(&btm) == 0);
	assert(strcmp(log_text, "encore radio: firmware_dump_start\n"
		      "encore radio: host_assert_state enabled=1 driver=4 reason=37\n"
		      "encore radio: paged_dump_result=-22\n"
		      "encore radio: paged_trace_result=-2\n") == 0);

	btm.dump_state = STP_DUMP_PENDING;
	btm.rFreeOpQ = 1;
	log_text[0] = '\0';
	assert(stp_btm_run_dump_recovery(&btm) == 1);
	assert(calls[0] == 1 && calls[1] == 1 && calls[2] == 2 && cleanup == 2);
	assert(strstr(log_text, "diagnostics_skipped queue_pressure\n"));

	enabled = 0;
	btm.dump_state = STP_DUMP_PENDING;
	assert(stp_btm_run_dump_recovery(&btm) == 1);
	assert(calls[2] == 2 && cleanup == 2 && strstr(log_text, "reset_disabled\n"));

	/* Disabled state must not label an old reason as this incident's cause. */
	debug_state.host_assert_info.assert_from_host = 0;
	log_text[0] = '\0';
	stp_dbg_log_host_assert();
	assert(strcmp(log_text, "encore radio: host_assert_state enabled=0\n") == 0);
	g_stp_dbg_cpupcr = NULL;
	log_text[0] = '\0';
	stp_dbg_log_host_assert();
	assert(strcmp(log_text, "encore radio: host_assert_state unavailable\n") == 0);

	log_text[0] = '\0';
	stp_dbg_log_assert_signature((const UINT8 *)"assert@radio.c_123");
	assert(strcmp(log_text, "encore radio: assert_signature=assert@radio.c_123\n") == 0);
	log_text[0] = '\0';
	stp_dbg_log_assert_signature((const UINT8 *)"assert@x\n\r\t\033\377%p");
	assert(strcmp(log_text, "encore radio: assert_signature=assert@x?????%p\n") == 0);
	UINT8 unterminated[STP_ASSERT_INFO_SIZE];
	memset(unterminated, 'x', sizeof(unterminated));
	log_text[0] = '\0';
	stp_dbg_log_assert_signature(unterminated);
	const char *signature = strstr(log_text, "assert_signature=") + strlen("assert_signature=");
	assert(strspn(signature, "x") == sizeof(unterminated));
	assert(strcmp(signature + sizeof(unterminated), "\n") == 0);
}
