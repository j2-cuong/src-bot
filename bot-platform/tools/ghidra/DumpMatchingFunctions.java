// @category BotAI
import ghidra.app.script.GhidraScript;
import ghidra.program.model.listing.Function;

public class DumpMatchingFunctions extends GhidraScript {
    public void run() throws Exception {
        String query = getScriptArgs().length == 0 ? "" : getScriptArgs()[0].toLowerCase();
        for (Function f : currentProgram.getFunctionManager().getFunctions(true)) {
            if (f.getName(true).toLowerCase().matches(".*(" + query + ").*")) {
                println(f.getEntryPoint() + " " + f.getName(true));
            }
        }
    }
}
