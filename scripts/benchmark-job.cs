using System;
using System.ComponentModel;
using System.Runtime.InteropServices;

public sealed class EditorBenchmarkJob : IDisposable
{
    [StructLayout(LayoutKind.Sequential)]
    private struct Accounting
    {
        public long UserTime, KernelTime, PeriodUserTime, PeriodKernelTime;
        public uint PageFaults, TotalProcesses, ActiveProcesses, TerminatedProcesses;
    }

    public sealed class Sample
    {
        public double CPUSeconds;
        public uint TotalProcesses;
        public int[] ProcessIds;
    }

    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern IntPtr CreateJobObject(IntPtr attributes, string name);
    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool AssignProcessToJobObject(IntPtr job, IntPtr process);
    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool TerminateJobObject(IntPtr job, uint exitCode);
    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool QueryInformationJobObject(IntPtr job, int kind, IntPtr buffer, uint length, IntPtr returnedLength);
    [DllImport("kernel32.dll")]
    private static extern bool CloseHandle(IntPtr handle);

    private IntPtr job;
    private IntPtr buffer;
    private const int BasicAccountingInformation = 1;
    private const int BasicProcessIdList = 3;
    private const int ProcessListHeaderSize = 2 * sizeof(uint);
    private const int ProcessCapacity = 64;
    private static readonly int BufferSize = ProcessListHeaderSize + ProcessCapacity * IntPtr.Size;

    public EditorBenchmarkJob(IntPtr process)
    {
        job = CreateJobObject(IntPtr.Zero, null);
        if (job == IntPtr.Zero) throw new Win32Exception();
        if (!AssignProcessToJobObject(job, process))
        {
            int error = Marshal.GetLastWin32Error();
            Dispose();
            throw new Win32Exception(error);
        }
        buffer = Marshal.AllocHGlobal(BufferSize);
    }

    public Sample Read()
    {
        if (job == IntPtr.Zero) throw new ObjectDisposedException("EditorBenchmarkJob");
        if (!QueryInformationJobObject(job, BasicAccountingInformation, buffer, (uint)Marshal.SizeOf(typeof(Accounting)), IntPtr.Zero))
            throw new Win32Exception();
        var accounting = (Accounting)Marshal.PtrToStructure(buffer, typeof(Accounting));
        if (!QueryInformationJobObject(job, BasicProcessIdList, buffer, (uint)BufferSize, IntPtr.Zero))
            throw new Win32Exception();
        int count = Marshal.ReadInt32(buffer, 4);
        if (count < 0 || count > ProcessCapacity) throw new InvalidOperationException("Benchmark process capacity exceeded");
        var ids = new int[count];
        for (int index = 0; index < count; index++)
            ids[index] = checked((int)Marshal.ReadIntPtr(buffer, ProcessListHeaderSize + index * IntPtr.Size).ToInt64());
        return new Sample { CPUSeconds = (accounting.UserTime + accounting.KernelTime) / 10000000.0, TotalProcesses = accounting.TotalProcesses, ProcessIds = ids };
    }

    public void Dispose()
    {
        if (buffer != IntPtr.Zero) { Marshal.FreeHGlobal(buffer); buffer = IntPtr.Zero; }
        if (job != IntPtr.Zero) { CloseHandle(job); job = IntPtr.Zero; }
    }

    public void Terminate()
    {
        if (!TerminateJobObject(job, 1)) throw new Win32Exception();
    }
}
