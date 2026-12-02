/* Synthetic I/O contract only: no ARM fault, kernel, or physical device. */
#include <assert.h>
#include <errno.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>

typedef uint32_t UINT32;
typedef uint8_t UINT8;
#define __iomem
#define CONSYS_EMI_MEM_SIZE (343 * 1024U)
#define STP_DBG_PAGED_TRACE_SIZE 2048U
#define STP_BTM_ERR_FUNC(...) ((void)0)
#define STP_BTM_INFO_FUNC(...) ((void)0)
#define min_t(type, a, b) ((type)(a) < (type)(b) ? (type)(a) : (type)(b))

static UINT8 device_memory[CONSYS_EMI_MEM_SIZE];
static UINT8 g_paged_dump_buffer[32 * 1024];
static UINT8 g_paged_trace_buffer[STP_DBG_PAGED_TRACE_SIZE];
static struct control { UINT32 emi_apmem_ctrl_chip_sync_len; } control;
static struct {
	UINT32 emi_phy_addr;
	struct control *p_ecso;
} emi = { .emi_phy_addr = 0x10000000, .p_ecso = &control }, *p_ecsi = &emi;
static UINT32 requested_len;
static int rejected_copy, io_reads, mapping_missing;

static UINT8 *wmt_plat_get_emi_virt_add(UINT32 offset)
{
	assert(offset < sizeof(device_memory));
	return mapping_missing ? NULL : device_memory + offset;
}

static UINT32 wmt_plat_get_dump_info(UINT32 field)
{
	assert(field == control.emi_apmem_ctrl_chip_sync_len);
	return requested_len;
}

void *osal_memcpy(void *to, const void *from, size_t count)
{
	uintptr_t address = (uintptr_t)from;
	if (address >= (uintptr_t)device_memory &&
	    address < (uintptr_t)device_memory + sizeof(device_memory)) {
		rejected_copy = 1;
		return to; /* Refuse the access rather than emulate an ARM crash. */
	}
	return memcpy(to, from, count);
}

void memcpy_fromio(void *to, const void *from, size_t count)
{
	uintptr_t offset = (uintptr_t)from - (uintptr_t)device_memory;
	assert(offset < sizeof(device_memory) && count <= sizeof(device_memory) - offset);
	assert((to == g_paged_dump_buffer && count <= sizeof(g_paged_dump_buffer)) ||
	       (to == g_paged_trace_buffer && count <= sizeof(g_paged_trace_buffer)));
	++io_reads;
	memcpy(to, from, count);
}

static int copy_dump(UINT32 dump_phy_addr, UINT32 len)
{
	UINT32 dump_len = 0, dump_offset = 0;
	UINT8 *dump_vir_addr = NULL;
	int ret = 0;
	(void)dump_offset; /* Only the fixed excerpt declares a checked offset. */
	requested_len = len;
	do {
#include "btm_dump_copy_under_test.h"
	} while (0);
	return ret;
}

static int copy_trace(UINT32 buffer_start, UINT32 buffer_idx)
{
	UINT32 trace_offset = 0, trace_len = 0;
	UINT8 *dump_vir_addr = NULL;
	int ret = 0;
	(void)trace_offset;
	(void)trace_len;
	do {
#include "btm_trace_copy_under_test.h"
	} while (0);
	return ret;
}

int main(int argc, char **argv)
{
	int old = argc == 2 && strcmp(argv[1], "old") == 0;
	for (size_t i = 0; i < sizeof(device_memory); i++)
		device_memory[i] = (UINT8)(i * 37 + i / 251 + 11);
	for (int trace = 0; trace <= 1; trace++) {
		int (*copy)(UINT32, UINT32) = trace ? copy_trace : copy_dump;
		UINT8 *out = trace ? g_paged_trace_buffer : g_paged_dump_buffer;
		size_t capacity = trace ? sizeof(g_paged_trace_buffer) : sizeof(g_paged_dump_buffer);
		rejected_copy = 0;
		memset(out, 0xa5, capacity);
		assert(copy(emi.emi_phy_addr + 13, 79) == 0);
		if (old) {
			assert(rejected_copy && io_reads == 0 && out[0] == 0xa5);
			printf("%s: ordinary copy rejected\n", trace ? "trace" : "dump");
			continue;
		}
		assert(!rejected_copy && memcmp(out, device_memory + 13, 79) == 0 && out[79] == 0xa5);
		/* Aligned and unaligned reads, and both sides of the destination limit. */
		assert(copy(emi.emi_phy_addr + 24, capacity) == 0);
		assert(memcmp(out, device_memory + 24, capacity) == 0);
		int reads = io_reads;
		assert(copy(emi.emi_phy_addr + 31, capacity + 1) == (trace ? 0 : -EINVAL));
		assert(io_reads == reads + trace);
		if (trace)
			assert(memcmp(out, device_memory + 31, capacity) == 0);
		/* Exact end of mapping is valid; one extra byte, underflow, and an
		 * offset at the end are rejected before accessing the synthetic I/O. */
		assert(copy(emi.emi_phy_addr + CONSYS_EMI_MEM_SIZE - 79, 79) == 0);
		assert(memcmp(out, device_memory + CONSYS_EMI_MEM_SIZE - 79, 79) == 0);
		reads = io_reads;
		assert(copy(emi.emi_phy_addr + CONSYS_EMI_MEM_SIZE - 79, 80) == -EINVAL);
		assert(copy(emi.emi_phy_addr - 1, 1) == -EINVAL);
		assert(copy(emi.emi_phy_addr + CONSYS_EMI_MEM_SIZE, 0) == -EINVAL);
		assert(copy(emi.emi_phy_addr + 1, UINT32_MAX) == (trace ? 0 : -EINVAL));
		assert(io_reads == reads + trace);
		mapping_missing = 1;
		reads = io_reads;
		assert(copy(emi.emi_phy_addr + 3, 8) == -2 && io_reads == reads);
		mapping_missing = 0;
		assert(!rejected_copy);
	}
	return old ? 1 : 0;
}
