// @category BotAI
import ghidra.app.script.GhidraScript;
import ghidra.program.model.address.Address;

public class DumpMemory extends GhidraScript {
    public void run() throws Exception {
        String[] args = getScriptArgs();
        Address start = toAddr(args[0]);
        int length = Integer.decode(args[1]);
        byte[] data = new byte[length];
        currentProgram.getMemory().getBytes(start, data);
        StringBuilder output = new StringBuilder(length * 2);
        for (byte value : data) {
            output.append(String.format("%02x", value & 0xff));
        }
        println(start + " " + output);
    }
}
