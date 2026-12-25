#define _GNU_SOURCE
#include <errno.h>
#include <grp.h>
#include <limits.h>
#include <linux/audit.h>
#include <linux/filter.h>
#include <linux/seccomp.h>
#include <stddef.h>
#include <stdint.h>
#include <string.h>
#include <sys/prctl.h>
#include <sys/socket.h>
#include <sys/syscall.h>
#include <unistd.h>

#if !defined(__x86_64__) || defined(__ILP32__)
#error "The pinned runner requires Linux x86-64"
#endif

#define DENY (SECCOMP_RET_ERRNO | EPERM)
#define BLOCK(nr) \
    BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, (nr), 0, 1), \
    BPF_STMT(BPF_RET | BPF_K, DENY)

static int isolate(void)
{
    struct sock_filter policy[] = {
        BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, arch)),
        BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, AUDIT_ARCH_X86_64, 1, 0),
        BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_KILL_PROCESS),
        BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, nr)),
        /* The native and x32 ABIs share the same audit architecture. */
        BPF_JUMP(BPF_JMP | BPF_JSET | BPF_K, 0x40000000U, 0, 1),
        BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_KILL_PROCESS),
        BLOCK(SYS_socket),
        BLOCK(SYS_connect),
        BLOCK(SYS_bind),
        BLOCK(SYS_listen),
        BLOCK(SYS_accept),
        BLOCK(SYS_accept4),
        BLOCK(SYS_sendto),
        BLOCK(SYS_recvfrom),
        BLOCK(SYS_sendmsg),
        BLOCK(SYS_recvmsg),
        BLOCK(SYS_sendmmsg),
        BLOCK(SYS_recvmmsg),
        BLOCK(SYS_io_uring_setup),
        BLOCK(SYS_io_uring_enter),
        BLOCK(SYS_io_uring_register),
        BLOCK(SYS_pidfd_getfd),
        BLOCK(SYS_ptrace),
        BLOCK(SYS_process_vm_readv),
        BLOCK(SYS_process_vm_writev),
        BLOCK(SYS_setns),
        BLOCK(SYS_unshare),
        BLOCK(SYS_bpf),
        /* libuv uses anonymous Unix socket pairs for child stdio. */
        BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, SYS_socketpair, 0, 3),
        BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, args[0])),
        BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, AF_UNIX, 1, 0),
        BPF_STMT(BPF_RET | BPF_K, DENY),
        BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ALLOW),
    };
    struct sock_fprog program = {
        .len = (unsigned short)(sizeof(policy) / sizeof(policy[0])),
        .filter = policy,
    };

    /* fd 0-2 are supplied by the trusted bridge as pipes or /dev/null. */
    if (syscall(SYS_close_range, 3U, UINT_MAX, 0U) < 0 ||
        prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) < 0 ||
        setgroups(0, 0) < 0 ||
        setresgid(65532, 65532, 65532) < 0 ||
        setresuid(65532, 65532, 65532) < 0)
        return -1;

    return prctl(PR_SET_SECCOMP, SECCOMP_MODE_FILTER, &program, 0, 0);
}

static int probe(void)
{
    const int families[] = {AF_INET, AF_INET6, AF_UNIX};
    for (size_t i = 0; i < sizeof(families) / sizeof(families[0]); i++) {
        if (socket(families[i], SOCK_STREAM, 0) != -1 || errno != EPERM)
            return -1;
    }
    if (syscall(SYS_io_uring_setup, 0U, 0) != -1 || errno != EPERM)
        return -1;
    return (getuid() == 65532 && getgid() == 65532 &&
            prctl(PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0) == 1) ? 0 : -1;
}

int main(int argc, char **argv)
{
    if (argc < 2 || isolate() < 0)
        return 125;
    if (strcmp(argv[1], "--probe") == 0)
        return probe() == 0 ? 0 : 125;
    execv(argv[1], argv + 1);
    return 126;
}
