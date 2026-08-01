// @category BotAI
import ghidra.app.script.GhidraScript;
import ghidra.program.model.address.Address;
import ghidra.program.model.listing.Function;
import ghidra.program.model.symbol.Reference;
import ghidra.program.model.symbol.ReferenceIterator;

public class DumpReferences extends GhidraScript {
    public void run() throws Exception {
        Address target = toAddr(getScriptArgs()[0]);
        ReferenceIterator it = currentProgram.getReferenceManager().getReferencesTo(target);
        while (it.hasNext()) {
            Reference r = it.next();
            Function f = currentProgram.getFunctionManager().getFunctionContaining(r.getFromAddress());
            println(r.getFromAddress() + " " + (f == null ? "<no-function>" : f.getEntryPoint()+" "+f.getName(true)));
        }
    }
}
