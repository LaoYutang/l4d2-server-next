#pragma semicolon 1
#pragma newdecls required

#include <sourcemod>

public Plugin myinfo = {
    name = "L4D2 Manager Console Log",
    author = "l4d2-server-next",
    description = "Confirm -condebug for a manager without process access",
    version = "1.0.0"
};

char session[17];
char marker[PLATFORM_MAX_PATH];
bool published;

public void OnPluginStart()
{
    if (!FindCommandLineParam("-condebug"))
        return;

    // A new ID binds the live RCON reply to this instance's game volume.
    BuildPath(Path_SM, marker, sizeof(marker), "data/l4d2_manager_condebug.txt");
    Format(session, sizeof(session), "%08X%08X", GetURandomInt(), GetURandomInt());
    // Publish a fresh file without opening a pre-existing marker for writing.
    char temp[PLATFORM_MAX_PATH];
    BuildPath(Path_SM, temp, sizeof(temp), "data/l4d2_manager_condebug.%s.tmp", session);
    File file = OpenFile(temp, "w");
    if (file == null)
    {
        SetFailState("Cannot write console log session ID");
        return;
    }
    bool written = file.WriteLine("%s", session);
    delete file;
    if (!written || (FileExists(marker) && !DeleteFile(marker)) || !RenameFile(marker, temp))
    {
        DeleteFile(temp);
        SetFailState("Cannot publish console log session ID");
        return;
    }
    published = true;
    RegServerCmd("l4d2_manager_condebug", OnConsoleLogQuery);
}

public Action OnConsoleLogQuery(int args)
{
    PrintToServer("condebug %s", session);
    return Plugin_Handled;
}

public void OnPluginEnd()
{
    if (published)
        DeleteFile(marker);
}
